package remotenode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"inferyard/studio/internal/remote"
)

const (
	defaultBridgeShutdownTimeout = 2 * time.Second
	bridgeCancelGraceTimeout     = 500 * time.Millisecond
)

// PythonRPCBridgeOptions configures lazy Python NodeRPC subprocess delegation.
type PythonRPCBridgeOptions struct {
	StateDir               string
	PythonExecutable       string
	ConfigPythonExecutable string
	UVPath                 string
	Env                    []string
	OnEvent                func(remote.ControlV2Frame)
	OnExit                 func()
	ShutdownTimeout        time.Duration
}

// PythonRPCBridge delegates extended Control v2 RPC methods to the local Python
// inferyard.node.rpc_bridge subprocess over line-delimited JSON stdin/stdout.
type PythonRPCBridge struct {
	opts   PythonRPCBridgeOptions
	nextID atomic.Uint64

	mu     sync.Mutex
	closed bool
	proc   *bridgeProcess
}

type bridgeRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type bridgeCancel struct {
	CancelID string `json:"cancel_id"`
}

type bridgeInbound struct {
	ID          string           `json:"id"`
	Result      json.RawMessage  `json:"result"`
	Error       *remote.RPCError `json:"error"`
	Event       string           `json:"event"`
	Data        json.RawMessage  `json:"data"`
	CoalesceKey string           `json:"coalesce_key"`
	Priority    string           `json:"priority"`
}

type bridgeResponse struct {
	result json.RawMessage
	err    *remote.RPCError
}

type bridgeProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	pendingMu sync.Mutex
	closed    bool
	pending   map[string]chan bridgeResponse

	done      chan struct{}
	closeOnce sync.Once
}

// NewPythonRPCBridge creates a lazy Python RPC bridge (spawning no subprocess until Call).
func NewPythonRPCBridge(opts PythonRPCBridgeOptions) *PythonRPCBridge {
	return &PythonRPCBridge{opts: opts}
}

// IsRunning reports whether a bridge subprocess is currently alive.
func (b *PythonRPCBridge) IsRunning() bool {
	b.mu.Lock()
	proc := b.proc
	b.mu.Unlock()
	return proc != nil && !proc.isDone()
}

// Call invokes method on the local Python NodeRPC bridge, lazily spawning or
// respawning the subprocess as needed, and forwarding ctx cancellation via cancel_id.
func (b *PythonRPCBridge) Call(
	ctx context.Context, requestID, method string, params json.RawMessage,
) (json.RawMessage, *remote.RPCError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	}
	if strings.TrimSpace(requestID) == "" {
		requestID = fmt.Sprintf("bridge-%d", b.nextID.Add(1))
	}
	proc, ch, rpcErr := b.prepareCall(requestID)
	if rpcErr != nil {
		return nil, rpcErr
	}
	defer proc.unregister(requestID)

	req := bridgeRequest{ID: requestID, Method: method, Params: normalizeBridgeParams(params)}
	if err := proc.writeJSON(req); err != nil {
		return nil, &remote.RPCError{Code: "bridge_exited", Message: fmt.Sprintf("write bridge request: %v", err)}
	}
	return b.awaitCallResult(ctx, proc, requestID, ch)
}

// Close shuts down the bridge subprocess cleanly via stdin EOF, falling back to
// killing only the bridge process after ShutdownTimeout without touching standalone services.
func (b *PythonRPCBridge) Close() error {
	b.mu.Lock()
	b.closed = true
	proc := b.proc
	b.proc = nil
	b.mu.Unlock()
	if proc == nil {
		return nil
	}
	proc.closeStdin()
	timer := time.NewTimer(b.shutdownTimeout())
	select {
	case <-proc.done:
		timer.Stop()
		return nil
	case <-timer.C:
	}
	if proc.cmd.Process != nil {
		_ = proc.cmd.Process.Kill()
	}
	<-proc.done
	return nil
}

func (b *PythonRPCBridge) prepareCall(requestID string) (*bridgeProcess, chan bridgeResponse, *remote.RPCError) {
	for range 2 {
		proc, rpcErr := b.ensureProcess()
		if rpcErr != nil {
			return nil, nil, rpcErr
		}
		ch := make(chan bridgeResponse, 1)
		if proc.register(requestID, ch) {
			return proc, ch, nil
		}
	}
	return nil, nil, &remote.RPCError{Code: "bridge_exited", Message: "python RPC bridge exited before accepting request"}
}

func (b *PythonRPCBridge) ensureProcess() (*bridgeProcess, *remote.RPCError) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, &remote.RPCError{Code: "cancelled", Message: "python RPC bridge closed"}
	}
	if b.proc != nil && !b.proc.isDone() {
		return b.proc, nil
	}
	b.proc = nil

	pythonExe, err := ResolvePythonExecutable(b.opts)
	if err != nil {
		return nil, &remote.RPCError{Code: "python_runtime_unavailable", Message: err.Error()}
	}
	proc, err := b.spawnProcess(pythonExe)
	if err != nil {
		return nil, &remote.RPCError{Code: "python_runtime_unavailable", Message: err.Error()}
	}
	b.proc = proc
	return proc, nil
}

func (b *PythonRPCBridge) spawnProcess(pythonExe string) (*bridgeProcess, error) {
	absStateDir, err := filepath.Abs(b.opts.StateDir)
	if err != nil {
		return nil, fmt.Errorf("resolve state dir: %w", err)
	}
	cmd := exec.Command(pythonExe, "-m", "inferyard.node.rpc_bridge", "--state-dir", filepath.Clean(absStateDir))
	if len(b.opts.Env) > 0 {
		cmd.Env = append([]string(nil), b.opts.Env...)
	} else {
		cmd.Env = os.Environ()
	}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("create bridge stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("create bridge stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start python RPC bridge: %w", err)
	}
	proc := &bridgeProcess{
		cmd:     cmd,
		stdin:   stdin,
		pending: make(map[string]chan bridgeResponse),
		done:    make(chan struct{}),
	}
	go b.readAndWait(proc, stdout)
	return proc, nil
}

func (b *PythonRPCBridge) readAndWait(proc *bridgeProcess, stdout io.ReadCloser) {
	defer func() {
		_ = stdout.Close()
		_ = proc.cmd.Wait()
		if b.shouldNotifyExit(proc) && b.opts.OnExit != nil {
			b.opts.OnExit()
		}
		b.clearProcIfMatch(proc)
		proc.finishAll(&remote.RPCError{
			Code:    "bridge_exited",
			Message: "python RPC bridge exited before completing request",
		})
	}()
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, err := readBridgeLine(reader)
		if len(line) > 0 {
			b.handleBridgeLine(proc, line)
		}
		if err != nil {
			return
		}
	}
}

func (b *PythonRPCBridge) handleBridgeLine(proc *bridgeProcess, line []byte) {
	var msg bridgeInbound
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}
	if msg.ID != "" {
		proc.resolve(msg.ID, bridgeResponse{result: msg.Result, err: msg.Error})
		return
	}
	if msg.Event != "" && b.opts.OnEvent != nil {
		b.opts.OnEvent(remote.ControlV2Frame{
			Type:        remote.ControlV2FrameEvent,
			Event:       msg.Event,
			Data:        append(json.RawMessage(nil), msg.Data...),
			CoalesceKey: msg.CoalesceKey,
			Priority:    msg.Priority,
		})
	}
}

func (b *PythonRPCBridge) awaitCallResult(
	ctx context.Context, proc *bridgeProcess, requestID string, ch <-chan bridgeResponse,
) (json.RawMessage, *remote.RPCError) {
	select {
	case resp := <-ch:
		return decodeBridgeResponse(resp)
	case <-ctx.Done():
		_ = proc.writeJSON(bridgeCancel{CancelID: requestID})
		return b.awaitCancelledResponse(proc, ch)
	case <-proc.done:
		select {
		case resp := <-ch:
			return decodeBridgeResponse(resp)
		default:
			return nil, &remote.RPCError{Code: "bridge_exited", Message: "python RPC bridge exited before completing request"}
		}
	}
}

func (b *PythonRPCBridge) awaitCancelledResponse(proc *bridgeProcess, ch <-chan bridgeResponse) (json.RawMessage, *remote.RPCError) {
	timer := time.NewTimer(bridgeCancelGraceTimeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		return decodeBridgeResponse(resp)
	case <-proc.done:
	case <-timer.C:
	}
	return nil, &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
}

func (b *PythonRPCBridge) shouldNotifyExit(proc *bridgeProcess) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.proc == proc || b.proc == nil
}

func (b *PythonRPCBridge) clearProcIfMatch(proc *bridgeProcess) {
	b.mu.Lock()
	if b.proc == proc {
		b.proc = nil
	}
	b.mu.Unlock()
}

func (b *PythonRPCBridge) shutdownTimeout() time.Duration {
	if b.opts.ShutdownTimeout > 0 {
		return b.opts.ShutdownTimeout
	}
	return defaultBridgeShutdownTimeout
}

func (p *bridgeProcess) isDone() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *bridgeProcess) register(id string, ch chan bridgeResponse) bool {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if p.closed {
		return false
	}
	p.pending[id] = ch
	return true
}

func (p *bridgeProcess) unregister(id string) {
	p.pendingMu.Lock()
	delete(p.pending, id)
	p.pendingMu.Unlock()
}

func (p *bridgeProcess) resolve(id string, resp bridgeResponse) {
	p.pendingMu.Lock()
	ch := p.pending[id]
	delete(p.pending, id)
	p.pendingMu.Unlock()
	if ch != nil {
		select {
		case ch <- resp:
		default:
		}
	}
}

func (p *bridgeProcess) finishAll(rpcErr *remote.RPCError) {
	p.closeOnce.Do(func() {
		p.pendingMu.Lock()
		p.closed = true
		for id, ch := range p.pending {
			select {
			case ch <- bridgeResponse{err: rpcErr}:
			default:
			}
			delete(p.pending, id)
		}
		p.pendingMu.Unlock()
		close(p.done)
	})
}

func (p *bridgeProcess) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err = p.stdin.Write(raw)
	return err
}

func (p *bridgeProcess) closeStdin() {
	p.writeMu.Lock()
	_ = p.stdin.Close()
	p.writeMu.Unlock()
}

func normalizeBridgeParams(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage("{}")
	}
	return trimmed
}

func decodeBridgeResponse(resp bridgeResponse) (json.RawMessage, *remote.RPCError) {
	if resp.err != nil {
		code := strings.TrimSpace(resp.err.Code)
		if code == "" {
			code = "operation_failed"
		}
		return nil, &remote.RPCError{Code: code, Message: resp.err.Message, Details: resp.err.Details}
	}
	trimmed := bytes.TrimSpace(resp.result)
	if len(trimmed) == 0 {
		return json.RawMessage("{}"), nil
	}
	if !json.Valid(trimmed) {
		return nil, &remote.RPCError{Code: "internal_error", Message: "invalid JSON result from python RPC bridge"}
	}
	return append(json.RawMessage(nil), trimmed...), nil
}

func readBridgeLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > remote.MaxControlLineBytes {
			return nil, fmt.Errorf("bridge response line exceeds %d bytes", remote.MaxControlLineBytes)
		}
		buf = append(buf, frag...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return bytes.TrimSpace(buf), err
		}
	}
}
