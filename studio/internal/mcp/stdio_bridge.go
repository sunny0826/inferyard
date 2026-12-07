package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxBridgeResponseBytes = 32 << 20 // 32 MiB
	maxConcurrentRequests  = 32
	defaultEOFDrainTimeout = 2 * time.Second
	cancelWaitTimeout      = 2 * time.Second
)

var errStdinLineTooLarge = errors.New("stdin JSON-RPC message exceeds maximum size")

// BridgeOptions configures the stdio MCP bridge (`inferyard-studio mcp`).
type BridgeOptions struct {
	EndpointPath string
}

// StdioBridge forwards newline-delimited JSON-RPC 2.0 over stdio to the running Studio MCP HTTP server.
type StdioBridge struct {
	endpointPath    string
	client          *http.Client
	maxRespBytes    int64
	eofDrainTimeout time.Duration
	mu              sync.Mutex
	writeMu         sync.Mutex
	cached          *EndpointRecord
	protocolVer     string
}

type onlineHTTPError struct {
	statusCode int
	message    string
}

func (e *onlineHTTPError) Error() string { return e.message }

// NewStdioBridge constructs a bridge targeting endpointPath (resolved via ResolveEndpointPath if empty).
func NewStdioBridge(opts BridgeOptions) (*StdioBridge, error) {
	path, err := ResolveEndpointPath(opts.EndpointPath)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy: nil, // Never route loopback MCP calls through HTTP(S)_PROXY.
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:    maxConcurrentRequests,
		IdleConnTimeout: 60 * time.Second,
	}
	return &StdioBridge{
		endpointPath: path,
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxRespBytes:    maxBridgeResponseBytes,
		eofDrainTimeout: defaultEOFDrainTimeout,
	}, nil
}

// RunStdioBridge serves newline-delimited JSON-RPC 2.0 from stdin to stdout until EOF or ctx cancellation.
func RunStdioBridge(ctx context.Context, opts BridgeOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	bridge, err := NewStdioBridge(opts)
	if err != nil {
		return err
	}
	return bridge.Serve(ctx, stdin, stdout, stderr)
}

type readChunk struct {
	payload []byte
	err     error
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return nil, errStdinLineTooLarge
		}
		buf = append(buf, frag...)
		if err == nil {
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

// Serve reads lines from stdin and dispatches requests concurrently so long-running calls
// (such as remote node actions or pairing) never block follow-up requests on the same stdio stream.
// On ctx cancellation (SIGTERM/SIGINT), Serve cancels in-flight calls without waiting on blocked stdin reads.
// On stdin EOF, Serve briefly drains normal in-flight responses before cancelling any still-blocked calls.
func (b *StdioBridge) Serve(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	reqCtx, reqCancel := context.WithCancel(ctx)
	defer reqCancel()

	lines := make(chan readChunk, 1)
	go func() {
		defer close(lines)
		reader := bufio.NewReaderSize(stdin, 64*1024)
		for {
			line, err := readBoundedLine(reader, maxRPCBodyBytes)
			var payload []byte
			if len(line) > 0 {
				if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
					payload = append([]byte(nil), trimmed...)
				}
			}
			if len(payload) > 0 || err != nil {
				select {
				case lines <- readChunk{payload: payload, err: err}:
				case <-reqCtx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	sem := make(chan struct{}, maxConcurrentRequests)
	writeErrCh := make(chan error, 1)
	reportWriteErr := func(err error) {
		select {
		case writeErrCh <- err:
		default:
		}
		reqCancel()
	}
	drainWriteErr := func() error {
		select {
		case err := <-writeErrCh:
			return err
		default:
			return nil
		}
	}

	var wg sync.WaitGroup
	dispatchLine := func(payload []byte) {
		select {
		case sem <- struct{}{}:
		case <-reqCtx.Done():
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			reply := b.Dispatch(reqCtx, payload)
			if len(reply) == 0 {
				return
			}
			b.writeMu.Lock()
			var err error
			if reqCtx.Err() == nil {
				_, err = stdout.Write(append(reply, '\n'))
			}
			b.writeMu.Unlock()
			if err != nil {
				reportWriteErr(err)
			}
		}()
	}

	waitDone := func(timeout time.Duration) bool {
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
			return true
		case <-time.After(timeout):
			return false
		}
	}

	for {
		select {
		case <-ctx.Done():
			reqCancel()
			waitDone(cancelWaitTimeout)
			return nil
		case wErr := <-writeErrCh:
			reqCancel()
			waitDone(cancelWaitTimeout)
			return wErr
		case chunk, ok := <-lines:
			if !ok {
				b.drainAndCancel(&wg, reqCancel)
				return drainWriteErr()
			}
			if len(chunk.payload) > 0 {
				dispatchLine(chunk.payload)
			}
			if chunk.err != nil {
				if errors.Is(chunk.err, io.EOF) {
					b.drainAndCancel(&wg, reqCancel)
					return drainWriteErr()
				}
				if errors.Is(chunk.err, errStdinLineTooLarge) {
					errLine, _ := json.Marshal(rpcErrorResponse(nil, -32600, chunk.err.Error()))
					b.writeMu.Lock()
					_, _ = stdout.Write(append(errLine, '\n'))
					b.writeMu.Unlock()
				}
				reqCancel()
				waitDone(cancelWaitTimeout)
				if stderr != nil {
					_, _ = fmt.Fprintf(stderr, "inferyard-studio mcp: read stdin: %v\n", chunk.err)
				}
				return chunk.err
			}
		}
	}
}

func (b *StdioBridge) drainAndCancel(wg *sync.WaitGroup, cancel context.CancelFunc) {
	drain := b.eofDrainTimeout
	if drain <= 0 {
		drain = defaultEOFDrainTimeout
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-time.After(drain):
		cancel()
		select {
		case <-done:
		case <-time.After(cancelWaitTimeout):
		}
	}
}

// Dispatch forwards one JSON-RPC payload to the active Studio instance, falling back gracefully if Studio is offline.
func (b *StdioBridge) Dispatch(ctx context.Context, payload []byte) []byte {
	reply, err := b.forwardWithReconnect(ctx, payload)
	if err == nil {
		return reply
	}
	var onlineErr *onlineHTTPError
	if errors.As(err, &onlineErr) {
		return bridgeErrorPayload(payload, -32000, onlineErr.message)
	}
	offline := NewOfflineHandler(fmt.Sprintf("endpoint %s: %v", b.endpointPath, err))
	fallback, isInit, negotiated := offline.HandlePayload(ctx, payload)
	if isInit {
		b.setProtocolVersion(negotiated)
	}
	return fallback
}

func (b *StdioBridge) forwardWithReconnect(ctx context.Context, payload []byte) ([]byte, error) {
	isInit := payloadHasInitialize(payload)
	rec, fromCache, err := b.loadEndpoint(false)
	if err != nil {
		return nil, err
	}
	reply, statusCode, err := b.post(ctx, rec, payload, isInit)
	if err == nil && statusCode != http.StatusUnauthorized {
		return reply, nil
	}
	var onlineErr *onlineHTTPError
	if errors.As(err, &onlineErr) {
		return nil, onlineErr
	}
	// If the cached endpoint failed (e.g. Studio restarted on a new port/token), reload once from disk.
	if fromCache {
		rec2, _, reloadErr := b.loadEndpoint(true)
		if reloadErr != nil {
			b.invalidateCache()
			return nil, reloadErr
		}
		if rec2.URL != rec.URL || rec2.Token != rec.Token {
			reply, statusCode, err = b.post(ctx, rec2, payload, isInit)
			if err == nil && statusCode != http.StatusUnauthorized {
				return reply, nil
			}
			if errors.As(err, &onlineErr) {
				return nil, onlineErr
			}
		}
	}
	b.invalidateCache()
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("studio MCP rejected authentication (HTTP %d)", statusCode)
}

func (b *StdioBridge) loadEndpoint(forceReload bool) (EndpointRecord, bool, error) {
	b.mu.Lock()
	if !forceReload && b.cached != nil {
		rec := *b.cached
		b.mu.Unlock()
		return rec, true, nil
	}
	b.mu.Unlock()

	rec, err := ReadEndpointRecord(b.endpointPath)
	if err != nil {
		return EndpointRecord{}, false, err
	}
	b.mu.Lock()
	b.cached = &rec
	b.mu.Unlock()
	return rec, false, nil
}

func (b *StdioBridge) invalidateCache() {
	b.mu.Lock()
	b.cached = nil
	b.mu.Unlock()
}

func (b *StdioBridge) setProtocolVersion(ver string) {
	if !isSupportedProtocolVersion(ver) {
		return
	}
	b.mu.Lock()
	b.protocolVer = ver
	b.mu.Unlock()
}

func (b *StdioBridge) post(ctx context.Context, rec EndpointRecord, payload []byte, isInit bool) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rec.URL, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+rec.Token)

	b.mu.Lock()
	protoVer := b.protocolVer
	b.mu.Unlock()
	if !isInit && protoVer != "" {
		req.Header.Set("MCP-Protocol-Version", protoVer)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.StatusCode, nil
	}
	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.StatusCode, nil
	}
	limit := b.maxRespBytes
	if limit <= 0 {
		limit = maxBridgeResponseBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(body)) > limit {
		return nil, resp.StatusCode, &onlineHTTPError{
			statusCode: resp.StatusCode,
			message:    fmt.Sprintf("studio MCP response exceeded bridge limit (%d bytes)", limit),
		}
	}
	if resp.StatusCode != http.StatusOK {
		detail := strings.TrimSpace(string(body))
		if detail == "" {
			detail = http.StatusText(resp.StatusCode)
		}
		return nil, resp.StatusCode, &onlineHTTPError{
			statusCode: resp.StatusCode,
			message:    fmt.Sprintf("studio MCP HTTP %d: %s", resp.StatusCode, detail),
		}
	}
	if isInit {
		if ver := strings.TrimSpace(resp.Header.Get("MCP-Protocol-Version")); ver != "" {
			b.setProtocolVersion(ver)
		}
	}
	return bytes.TrimSpace(body), resp.StatusCode, nil
}

func payloadHasInitialize(payload []byte) bool {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '[' {
		var batch []rpcRequest
		if json.Unmarshal(trimmed, &batch) != nil {
			return false
		}
		for _, item := range batch {
			if item.Method == "initialize" {
				return true
			}
		}
		return false
	}
	var req rpcRequest
	return json.Unmarshal(trimmed, &req) == nil && req.Method == "initialize"
}

func bridgeErrorPayload(payload []byte, code int, message string) []byte {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var batch []rpcRequest
		if json.Unmarshal(trimmed, &batch) == nil {
			replies := make([]rpcResponse, 0, len(batch))
			for _, item := range batch {
				if len(item.ID) == 0 || string(bytes.TrimSpace(item.ID)) == "null" {
					continue
				}
				replies = append(replies, rpcErrorResponse(item.ID, code, message))
			}
			if len(replies) == 0 {
				return nil
			}
			raw, _ := json.Marshal(replies)
			return raw
		}
	}
	var req rpcRequest
	if json.Unmarshal(trimmed, &req) == nil {
		if len(req.ID) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
			return nil
		}
		raw, _ := json.Marshal(rpcErrorResponse(req.ID, code, message))
		return raw
	}
	raw, _ := json.Marshal(rpcErrorResponse(nil, code, message))
	return raw
}
