package remote

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestTunnelBidirectionalLargeStream(t *testing.T) {
	h := startTestHub(t)
	paired, certificate := approvePairing(t, h)
	echoAddr, echoPort := startEchoServer(t)

	v2 := startV2TestNode(t, h, certificate, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-node", Platform: "linux/amd64"},
		ProtocolVersion: ProtocolVersionV2,
	}, echoAddr)
	defer v2.close()
	h.waitEvent(t, HubEventPeerConnected)

	info, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-test", RemotePort: echoPort,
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
	<-v2.done
}

func TestTunnelRejectsUnknownStreamAndPortExhaustion(t *testing.T) {
	h := startTestHub(t)
	paired, certificate := approvePairing(t, h)
	v2 := startV2TestNode(t, h, certificate, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-node", Platform: "linux/amd64"},
		ProtocolVersion: ProtocolVersionV2,
	}, "")
	defer v2.close()
	h.waitEvent(t, HubEventPeerConnected)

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
	v2 := startV2TestNode(t, h, certificate, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-node", Platform: "linux/amd64"},
		ProtocolVersion: ProtocolVersionV2,
	}, "")
	defer v2.close()
	h.waitEvent(t, HubEventPeerConnected)

	peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("peer missing")
	}
	v2Peer := peer.(*controlV2Peer)
	entry, err := v2Peer.registerRPCCall("dup-id")
	must(t, err)
	for range 3 {
		v2.sendHigh(ControlV2Frame{
			Type:          ControlV2FrameRPCResp,
			RequestID:     "dup-id",
			TerminalState: RPCStateCompleted,
			Result:        json.RawMessage(`{}`),
		})
	}
	select {
	case <-entry.respCh:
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
