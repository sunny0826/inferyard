package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func startEchoServer(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), ln.Addr().(*net.TCPAddr).Port
}

func (h *testHub) clientTLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      h.hub.ca.pool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{cert},
	}
}

func dialReverseTunnel(h *testHub, cert tls.Certificate, streamID, targetAddr string) {
	remoteSvc, err := net.Dial("tcp", targetAddr)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := DialTunnelV1(ctx, h.hub.Addr(), h.clientTLSConfig(cert), streamID)
	if err != nil {
		_ = remoteSvc.Close()
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(stream, remoteSvc) }()
	go func() { defer wg.Done(); _, _ = io.Copy(remoteSvc, stream) }()
	wg.Wait()
	_ = stream.Close()
	_ = remoteSvc.Close()
}

func dialLocalEcho(t *testing.T, localPort int) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func assertEchoOnConn(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	writeErr := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		writeErr <- err
	}()
	got := make([]byte, len(payload))
	_, err := io.ReadFull(conn, got)
	must(t, err)
	must(t, <-writeErr)
	if !bytes.Equal(got, payload) {
		t.Fatalf("tunnel echo payload mismatch (%d bytes)", len(payload))
	}
}

func assertNoPeerLifecycleEvents(t *testing.T, events <-chan HubEvent, wait time.Duration) {
	t.Helper()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case ev := <-events:
			if ev.Type == HubEventPeerConnected || ev.Type == HubEventPeerDisconnected {
				t.Fatalf("unexpected peer lifecycle event during isolated phase: %+v", ev)
			}
		case <-timer.C:
			return
		}
	}
}

type v1TestNode struct {
	conn        *tls.Conn
	writeMu     sync.Mutex
	done        chan struct{}
	tunnelCount atomic.Int64
}

func startV1TestNode(t *testing.T, h *testHub, cert tls.Certificate, nodeID, echoAddr string) *v1TestNode {
	t.Helper()
	conn, reader := h.dialControl(t, cert, nodeID)
	node := &v1TestNode{conn: conn, done: make(chan struct{})}
	go func() {
		defer close(node.done)
		for {
			frame, err := decodeWireLine(reader)
			if err != nil {
				return
			}
			switch {
			case frame.Method == "echo":
				node.write(wireFrame{ID: frame.ID, Result: frame.Params})
			case frame.Event == EventPing:
				node.write(wireFrame{Event: EventPong, Data: frame.Data})
			case frame.Event == EventOpenTunnel && echoAddr != "":
				var req struct {
					StreamID string `json:"stream_id"`
				}
				if json.Unmarshal(frame.Data, &req) == nil && req.StreamID != "" {
					node.tunnelCount.Add(1)
					go dialReverseTunnel(h, cert, req.StreamID, echoAddr)
				}
			}
		}
	}()
	return node
}

func (n *v1TestNode) write(frame wireFrame) {
	n.writeMu.Lock()
	defer n.writeMu.Unlock()
	_ = writeJSONLine(n.conn, frame)
}

func (n *v1TestNode) close() { _ = n.conn.Close() }

type v2TestNode struct {
	conn        *tls.Conn
	highTx      chan ControlV2Frame
	lowTx       chan ControlV2Frame
	acks        chan ControlV2MigrationAck
	slowStarted chan string
	done        chan struct{}
	stopOnce    sync.Once
	stopCh      chan struct{}
	tunnelCount atomic.Int64
	cancelCount atomic.Int64
	inflightMu  sync.Mutex
	inflightCxl map[string]context.CancelFunc
}

func startV2TestNode(t *testing.T, h *testHub, cert tls.Certificate, hello ControlV2Hello, echoAddr string) *v2TestNode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := DialControlV2(ctx, h.hub.Addr(), h.clientTLSConfig(cert))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	helloData, err := json.Marshal(hello)
	must(t, err)
	must(t, WriteControlV2Frame(conn, ControlV2Frame{
		Type:        ControlV2FrameHello,
		MigrationID: hello.MigrationID,
		Data:        helloData,
	}))
	node := &v2TestNode{
		conn:        conn,
		highTx:      make(chan ControlV2Frame, 256),
		lowTx:       make(chan ControlV2Frame, 512),
		acks:        make(chan ControlV2MigrationAck, 16),
		slowStarted: make(chan string, 16),
		done:        make(chan struct{}),
		stopCh:      make(chan struct{}),
		inflightCxl: make(map[string]context.CancelFunc),
	}
	reader := bufio.NewReaderSize(conn, 64*1024)
	go node.writeLoop()
	go node.readLoop(h, cert, reader, echoAddr)
	return node
}

func (n *v2TestNode) sendHigh(frame ControlV2Frame) {
	select {
	case n.highTx <- frame:
	case <-n.stopCh:
	}
}

func (n *v2TestNode) sendLow(frame ControlV2Frame) bool {
	select {
	case n.lowTx <- frame:
		return true
	case <-n.stopCh:
		return false
	}
}

func (n *v2TestNode) writeLoop() {
	for {
		select {
		case <-n.stopCh:
			return
		case frame := <-n.highTx:
			if err := WriteControlV2Frame(n.conn, frame); err != nil {
				n.close()
				return
			}
			continue
		default:
		}
		select {
		case <-n.stopCh:
			return
		case frame := <-n.highTx:
			if err := WriteControlV2Frame(n.conn, frame); err != nil {
				n.close()
				return
			}
		case frame := <-n.lowTx:
			if err := WriteControlV2Frame(n.conn, frame); err != nil {
				n.close()
				return
			}
		}
	}
}

func (n *v2TestNode) readLoop(h *testHub, cert tls.Certificate, reader *bufio.Reader, echoAddr string) {
	defer func() {
		n.stopOnce.Do(func() { close(n.stopCh) })
		n.inflightMu.Lock()
		for id, cancel := range n.inflightCxl {
			cancel()
			delete(n.inflightCxl, id)
		}
		n.inflightMu.Unlock()
		close(n.done)
	}()
	for {
		frame, err := ReadControlV2Frame(reader)
		if err != nil {
			return
		}
		switch frame.Type {
		case ControlV2FrameMigrationAck:
			select {
			case n.acks <- frame.MigrationAck():
			default:
			}
		case ControlV2FramePing:
			n.sendHigh(ControlV2Frame{Type: ControlV2FramePong, RequestID: frame.RequestID, Data: frame.Data})
		case ControlV2FrameOpenTunnel:
			if echoAddr != "" && frame.StreamID != "" {
				n.tunnelCount.Add(1)
				go dialReverseTunnel(h, cert, frame.StreamID, echoAddr)
			}
		case ControlV2FrameRPCCancel:
			n.inflightMu.Lock()
			cancel := n.inflightCxl[frame.RequestID]
			n.inflightMu.Unlock()
			if cancel != nil {
				n.cancelCount.Add(1)
				cancel()
			}
		case ControlV2FrameRPCReq:
			n.handleRPC(frame)
		}
	}
}

func (n *v2TestNode) handleRPC(frame ControlV2Frame) {
	switch frame.Method {
	case "echo":
		n.sendHigh(ControlV2Frame{
			Type: ControlV2FrameRPCResp, RequestID: frame.RequestID,
			TerminalState: RPCStateCompleted, Result: frame.Params,
		})
	case "slow_cancel":
		ctx, cancel := context.WithCancel(context.Background())
		n.inflightMu.Lock()
		n.inflightCxl[frame.RequestID] = cancel
		n.inflightMu.Unlock()
		select {
		case n.slowStarted <- frame.RequestID:
		default:
		}
		go func(reqID string) {
			defer func() {
				n.inflightMu.Lock()
				delete(n.inflightCxl, reqID)
				n.inflightMu.Unlock()
			}()
			select {
			case <-ctx.Done():
				n.sendHigh(ControlV2Frame{
					Type: ControlV2FrameRPCResp, RequestID: reqID, TerminalState: RPCStateCancelled,
					Error: &RPCError{Code: "cancelled", Message: "request cancelled"},
				})
			case <-n.stopCh:
			}
		}(frame.RequestID)
	}
}

func (n *v2TestNode) waitAck(t *testing.T, wantState MigrationState) ControlV2MigrationAck {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ack := <-n.acks:
			if ack.State == wantState {
				return ack
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for migration_ack state=%q", wantState)
		}
	}
}

func (n *v2TestNode) close() {
	n.stopOnce.Do(func() { close(n.stopCh) })
	_ = n.conn.Close()
}
