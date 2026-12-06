package remote

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestTunnelBidirectionalLargeStream(t *testing.T) {
	h := startTestHub(t)
	paired, certificate := approvePairing(t, h)
	echoListener, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = echoListener.Close() })
	go func() {
		for {
			c, err := echoListener.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	_, controlReader := h.dialControl(t, certificate, paired.NodeID)
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		for {
			frame, err := decodeWireLine(controlReader)
			if err != nil {
				return
			}
			if frame.Event != EventOpenTunnel {
				continue
			}
			var req struct {
				StreamID string `json:"stream_id"`
			}
			if json.Unmarshal(frame.Data, &req) != nil {
				return
			}
			go func() {
				remoteSvc, err := net.Dial("tcp", echoListener.Addr().String())
				if err != nil {
					return
				}
				stream, err := tls.Dial("tcp", h.hub.Addr(), &tls.Config{
					MinVersion: tls.VersionTLS13, RootCAs: h.hub.ca.pool, ServerName: "localhost",
					Certificates: []tls.Certificate{certificate},
				})
				if err != nil {
					_ = remoteSvc.Close()
					return
				}
				_, _ = io.WriteString(stream, HandshakeTunnelPrefix+req.StreamID+"\n")
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); _, _ = io.Copy(stream, remoteSvc) }()
				go func() { defer wg.Done(); _, _ = io.Copy(remoteSvc, stream) }()
				wg.Wait()
				_ = stream.Close()
				_ = remoteSvc.Close()
			}()
		}
	}()
	info, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-test", RemotePort: echoListener.Addr().(*net.TCPAddr).Port,
	})
	must(t, err)
	if info.LocalPort < DefaultTunnelMin || info.LocalPort > DefaultTunnelMax {
		t.Fatalf("allocated port = %d", info.LocalPort)
	}
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", info.LocalPort))
	must(t, err)
	payload := make([]byte, 2*1024*1024+137)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	writeDone := make(chan error, 1)
	go func() { _, err := conn.Write(payload); writeDone <- err }()
	received := make([]byte, len(payload))
	_, err = io.ReadFull(conn, received)
	must(t, err)
	must(t, <-writeDone)
	if sha256.Sum256(received) != sha256.Sum256(payload) {
		t.Fatal("large tunnel payload was corrupted")
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.hub.Tunnels()[0].ActiveConns != 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := h.hub.Tunnels()[0].ActiveConns; got != 1 {
		t.Fatalf("active connections = %d", got)
	}
	must(t, h.hub.CloseTunnel(info.TunnelID))
	_ = conn.Close()
	h.waitEvent(t, HubEventTunnelClosed)
	if err := h.hub.CloseTunnel(info.TunnelID); !errors.Is(err, ErrTunnelNotFound) {
		t.Fatalf("second close error = %v", err)
	}
	_ = h.hub.RevokeNode(paired.NodeID)
	<-agentDone
}

func TestTunnelRejectsUnknownStreamAndPortExhaustion(t *testing.T) {
	h := startTestHub(t)
	paired, certificate := approvePairing(t, h)
	_, _ = h.dialControl(t, certificate, paired.NodeID)
	conn, reader := h.dialTLS(t, &certificate)
	_, _ = io.WriteString(conn, HandshakeTunnelPrefix+"unknown\n")
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := readWireLine(reader, 32); err == nil {
		t.Fatal("unknown tunnel stream accepted")
	}
	occupied, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", DefaultTunnelMin))
	must(t, err)
	defer occupied.Close()
	h.hub.cfg.TunnelPortMax = DefaultTunnelMin
	if _, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-test", RemotePort: 8000,
	}); !errors.Is(err, ErrTunnelPortExhaust) {
		t.Fatalf("port exhaustion error = %v", err)
	}
}

func TestHubCloseDoesNotDeadlockOnStalledUnauthenticatedPairConnOrDuplicateRPC(t *testing.T) {
	h := startTestHub(t)
	stalled, _ := h.dialTLS(t, nil)
	_, _ = io.WriteString(stalled, HandshakePairPrefix+"\n")

	paired, certificate := approvePairing(t, h)
	ctrlConn, _ := h.dialControl(t, certificate, paired.NodeID)
	peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("peer missing")
	}
	np := peer.(*nodePeer)
	np.pendingMu.Lock()
	ch := make(chan rpcResponse, 1)
	np.pending["dup-id"] = ch
	np.pendingMu.Unlock()
	for range 3 {
		_ = writeJSONLine(ctrlConn, map[string]any{"id": "dup-id", "ok": true, "result": map[string]any{}})
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("did not receive first RPC response")
	}

	closed := make(chan error, 1)
	go func() { closed <- h.hub.Close() }()
	select {
	case err := <-closed:
		must(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("hub.Close deadlocked on stalled connection or duplicate RPC frame")
	}
}

func TestPendingTunnelStreamDeliverAfterCloseClosesLateConn(t *testing.T) {
	p := &pendingTunnelStream{
		id: "s1", nodeID: "n1", ready: make(chan tunnelAttachment, 1), done: make(chan struct{}),
	}
	p.close()
	c1, c2 := net.Pipe()
	defer c2.Close()
	if p.deliver(c1) {
		t.Fatal("deliver succeeded after close")
	}
	if _, err := c2.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected late delivered conn to be closed immediately")
	}
}
