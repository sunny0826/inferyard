package e2e

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
	"inferyard/studio/internal/remotenode"
)

func serveStageCEchoServer() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(1)
	}
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		_ = ln.Close()
		os.Exit(0)
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	ready, _ := json.Marshal(map[string]any{"port": port, "pid": os.Getpid()})
	_, _ = fmt.Fprintln(os.Stdout, string(ready))
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer func() { _ = c.Close() }()
			_, _ = io.Copy(c, c)
		}(conn)
	}
}

type stageCV1StubOptions struct {
	stateDir      string
	autostartDir  string
	hubAddr       string
	builtBin      string
	targetVersion string
	cliVersion    string
	autostartMode string
	failSwitch    bool
	pythonExe     string
	pythonPath    string
}

type stageCCandidateProc struct {
	cmd        *exec.Cmd
	pid        int64
	startTicks int64
	exited     chan struct{}
}

type v1WireFrame struct {
	ID     string           `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result any              `json:"result,omitempty"`
	OK     *bool            `json:"ok,omitempty"`
	Error  *remote.RPCError `json:"error,omitempty"`
	Event  string           `json:"event,omitempty"`
	Data   json.RawMessage  `json:"data,omitempty"`
}

type stageCV1Stub struct {
	opts      stageCV1StubOptions
	creds     *remotenode.Credentials
	autostart *stageCAutostart
	out       *syncBuffer
	cancel    context.CancelFunc
	exited    chan struct{}
	exitErr   error

	mu                sync.Mutex
	activeConn        *tls.Conn
	stagedBin         string
	candidate         *stageCCandidateProc
	tunnelConns       map[net.Conn]struct{}
	tunnelWG          sync.WaitGroup
	migrationSwitched atomic.Bool
}

func startStageCV1Stub(t *testing.T, opts stageCV1StubOptions) *stageCV1Stub {
	t.Helper()
	creds, err := remotenode.LoadCredentials(opts.stateDir)
	if err != nil {
		t.Fatalf("LoadCredentials(%s): %v", opts.stateDir, err)
	}
	autostart := newStageCAutostart(opts.stateDir, opts.autostartDir, opts.autostartMode, opts.failSwitch, opts.pythonPath)
	if err := autostart.installInitial(); err != nil {
		t.Fatalf("install initial isolated autostart: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stub := &stageCV1Stub{
		opts:        opts,
		creds:       creds,
		autostart:   autostart,
		out:         &syncBuffer{},
		cancel:      cancel,
		exited:      make(chan struct{}),
		tunnelConns: make(map[net.Conn]struct{}),
	}
	go func() {
		defer close(stub.exited)
		stub.exitErr = stub.run(ctx)
	}()
	t.Cleanup(stub.stop)
	return stub
}

func (s *stageCV1Stub) waitExited(t *testing.T, timeout time.Duration) error {
	t.Helper()
	select {
	case <-s.exited:
		return s.exitErr
	case <-time.After(timeout):
		t.Fatalf("timed out after %s waiting for v1 stub exit;\noutput:\n%s", timeout, s.out.String())
		return nil
	}
}

func (s *stageCV1Stub) stop() {
	s.cancel()
	s.mu.Lock()
	if s.activeConn != nil {
		_ = s.activeConn.Close()
	}
	for c := range s.tunnelConns {
		_ = c.Close()
	}
	s.mu.Unlock()
	<-s.exited
}

func (s *stageCV1Stub) run(ctx context.Context) error {
	for ctx.Err() == nil {
		if s.isCommittedOnDisk() {
			return s.finishCommittedMigration(ctx)
		}
		if err := s.runControlOnce(ctx); err != nil && ctx.Err() != nil {
			return nil
		}
		if s.awaitCommittedAfterDisconnect(ctx) {
			return s.finishCommittedMigration(ctx)
		}
		if !sleepWithCancel(ctx, 50*time.Millisecond) {
			return nil
		}
	}
	return nil
}

func (s *stageCV1Stub) runControlOnce(ctx context.Context) error {
	tlsCfg := s.creds.TLSConfig.Clone()
	tlsCfg.MinVersion = tls.VersionTLS13
	rawConn, err := (&tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: tlsCfg}).DialContext(ctx, "tcp", s.opts.hubAddr)
	if err != nil {
		return err
	}
	conn := rawConn.(*tls.Conn)
	s.setActiveConn(conn)
	defer func() {
		s.clearActiveConn(conn)
		_ = conn.Close()
	}()

	var writeMu sync.Mutex
	writeLine := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err = conn.Write(append(data, '\n'))
		return err
	}
	if err := s.sendV1Hello(conn, writeLine); err != nil {
		return err
	}

	stopClose := watchStubCancel(ctx, conn)
	defer stopClose()
	return s.readControlLoop(ctx, conn, writeLine)
}

func (s *stageCV1Stub) sendV1Hello(conn *tls.Conn, writeLine func(any) error) error {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, remote.HandshakeControlPrefix+"\n"); err != nil {
		return err
	}
	helloData, err := json.Marshal(map[string]any{
		"node_id":             s.creds.Config.NodeID,
		"hostname":            "stage-c-v1-stub",
		"os":                  runtime.GOOS,
		"arch":                runtime.GOARCH,
		"platform":            runtime.GOOS + "/" + runtime.GOARCH,
		"cli_version":         s.opts.cliVersion,
		"transport":           "mtls",
		"autostart_installed": true,
	})
	if err != nil {
		return err
	}
	return writeLine(v1WireFrame{Event: remote.EventHello, Data: helloData})
}

func (s *stageCV1Stub) readControlLoop(ctx context.Context, conn *tls.Conn, writeLine func(any) error) error {
	reader := bufio.NewReaderSize(conn, 64*1024)
	var rpcWG sync.WaitGroup
	defer rpcWG.Wait()
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}
		var frame v1WireFrame
		if json.Unmarshal(line, &frame) != nil {
			continue
		}
		switch {
		case frame.Event == remote.EventPing:
			_ = writeLine(v1WireFrame{Event: remote.EventPong, Data: frame.Data})
		case frame.Event == remote.EventOpenTunnel:
			s.startTunnel(ctx, frame.Data)
		case frame.Method != "":
			rpcWG.Add(1)
			go func(req v1WireFrame) {
				defer rpcWG.Done()
				s.handleRPC(req, writeLine)
			}(frame)
		}
	}
}

func (s *stageCV1Stub) startTunnel(ctx context.Context, raw json.RawMessage) {
	var req struct {
		StreamID   string `json:"stream_id"`
		TargetPort int    `json:"target_port"`
	}
	if json.Unmarshal(raw, &req) != nil || req.StreamID == "" || req.TargetPort <= 0 {
		return
	}
	s.tunnelWG.Add(1)
	go func() {
		defer s.tunnelWG.Done()
		s.bridgeTunnel(ctx, req.StreamID, req.TargetPort)
	}()
}

func (s *stageCV1Stub) bridgeTunnel(ctx context.Context, streamID string, targetPort int) {
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	localConn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dialCtx, "tcp", fmt.Sprintf("127.0.0.1:%d", targetPort))
	if err != nil {
		return
	}
	hubConn, err := remote.DialTunnelV1(dialCtx, s.opts.hubAddr, s.creds.TLSConfig, streamID)
	if err != nil {
		_ = localConn.Close()
		return
	}
	s.trackTunnel(localConn, hubConn)
	defer s.untrackTunnel(localConn, hubConn)

	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(hubConn, localConn); done <- struct{}{} }()
	go func() { _, _ = io.Copy(localConn, hubConn); done <- struct{}{} }()
	<-done
	_ = localConn.Close()
	_ = hubConn.Close()
	<-done
}

func (s *stageCV1Stub) trackTunnel(conns ...net.Conn) {
	s.mu.Lock()
	for _, c := range conns {
		s.tunnelConns[c] = struct{}{}
	}
	s.mu.Unlock()
}

func (s *stageCV1Stub) untrackTunnel(conns ...net.Conn) {
	s.mu.Lock()
	for _, c := range conns {
		delete(s.tunnelConns, c)
	}
	s.mu.Unlock()
}

func (s *stageCV1Stub) isCommittedOnDisk() bool {
	doc, err := readMigrationDoc(s.opts.stateDir)
	return err == nil && doc["state"] == "committed"
}

func (s *stageCV1Stub) awaitCommittedAfterDisconnect(ctx context.Context) bool {
	if s.isCommittedOnDisk() {
		return true
	}
	if !s.migrationSwitched.Load() {
		return false
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if s.isCommittedOnDisk() {
			return true
		}
		if !sleepWithCancel(ctx, 15*time.Millisecond) {
			return false
		}
	}
	return s.isCommittedOnDisk()
}

func (s *stageCV1Stub) finishCommittedMigration(ctx context.Context) error {
	_, _ = fmt.Fprintln(s.out, "node agent: runtime migration committed; exiting cleanly")
	drained := make(chan struct{})
	go func() {
		s.tunnelWG.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-ctx.Done():
		return nil
	}
	if err := s.autostart.finalizeHandoff(); err != nil {
		_, _ = fmt.Fprintf(s.out, "node agent: autostart handoff failed (%v)\n", err)
		return err
	}
	_ = updateMigrationDoc(s.opts.stateDir, map[string]any{"autostart_handed_off": true})
	return nil
}

func (s *stageCV1Stub) setActiveConn(conn *tls.Conn) {
	s.mu.Lock()
	s.activeConn = conn
	s.mu.Unlock()
}

func (s *stageCV1Stub) clearActiveConn(conn *tls.Conn) {
	s.mu.Lock()
	if s.activeConn == conn {
		s.activeConn = nil
	}
	s.mu.Unlock()
}

func watchStubCancel(ctx context.Context, conn *tls.Conn) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stop:
		}
	}()
	return func() { close(stop); <-done }
}

func sleepWithCancel(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
