package remote

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestControlV2_CandidateIsolationDoesNotKickActiveV1Peer(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)
	echoAddr, echoPort := startEchoServer(t)

	v1 := startV1TestNode(t, h, cert, paired.NodeID, echoAddr)
	defer v1.close()

	v1Peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("expected active v1 peer")
	}
	if _, isV1 := v1Peer.(*nodePeer); !isV1 {
		t.Fatalf("expected *nodePeer, got %T", v1Peer)
	}

	tunInfo, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-echo", RemotePort: echoPort,
	})
	must(t, err)
	h.waitEvent(t, HubEventTunnelOpened)

	activeConn := dialLocalEcho(t, tunInfo.LocalPort)
	assertEchoOnConn(t, activeConn, []byte("before-candidate-payload"))

	adopted := []AdoptedServiceInfo{{
		ServiceID: "svc-echo", PID: 4242, StartTicks: 987654, Port: echoPort, Endpoint: "http://127.0.0.1",
	}}
	const migID = "mig-iso-1"
	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2", Platform: "linux/amd64"},
		ProtocolVersion: ProtocolVersionV2,
		MigrationID:     migID,
		AdoptedServices: adopted,
	}, echoAddr)
	defer v2.close()

	ack := v2.waitAck(t, MigrationStatePending)
	if !ack.OK || ack.MigrationID != migID {
		t.Fatalf("unexpected candidate ack: %+v", ack)
	}

	candInfo, err := h.hub.CandidateReady(context.Background(), migID)
	must(t, err)
	if !candInfo.Connected || !candInfo.Probed || len(candInfo.AdoptedServices) != 1 ||
		candInfo.AdoptedServices[0].ServiceID != "svc-echo" || candInfo.AdoptedServices[0].PID != 4242 {
		t.Fatalf("unexpected candidate probe info: %+v", candInfo)
	}

	// Candidate events must not leak while isolated.
	v2.sendHigh(ControlV2Frame{Type: ControlV2FrameEvent, Event: EventServiceUpdated, Data: json.RawMessage(`{"service_id":"svc-echo"}`)})
	assertNoPeerLifecycleEvents(t, h.events, 120*time.Millisecond)

	currentPeer, ok := h.hub.Peer(paired.NodeID)
	if !ok || currentPeer != v1Peer || !v1Peer.Connected() {
		t.Fatalf("expected Hub.Peer to remain exact v1 peer; ok=%v same=%v connected=%v", ok, currentPeer == v1Peer, v1Peer.Connected())
	}

	var rpcRes map[string]string
	must(t, v1Peer.Call(context.Background(), "echo", map[string]string{"owner": "v1"}, &rpcRes))
	if rpcRes["owner"] != "v1" {
		t.Fatalf("unexpected v1 RPC reply: %+v", rpcRes)
	}
	assertEchoOnConn(t, activeConn, []byte("during-candidate-existing-stream"))
	secondConn := dialLocalEcho(t, tunInfo.LocalPort)
	assertEchoOnConn(t, secondConn, []byte("during-candidate-new-stream"))
	if v2.tunnelCount.Load() != 0 || v1.tunnelCount.Load() < 2 {
		t.Fatalf("expected all tunnels handled by v1 only; v1=%d v2=%d", v1.tunnelCount.Load(), v2.tunnelCount.Load())
	}
}

func TestControlV2_AtomicCommitAndTunnelContinuity(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)
	echoAddr, echoPort := startEchoServer(t)

	v1 := startV1TestNode(t, h, cert, paired.NodeID, echoAddr)
	defer v1.close()
	v1Peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("v1 peer missing")
	}

	tunInfo, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-echo", RemotePort: echoPort,
	})
	must(t, err)
	h.waitEvent(t, HubEventTunnelOpened)
	preConn := dialLocalEcho(t, tunInfo.LocalPort)
	assertEchoOnConn(t, preConn, []byte("pre-commit-v1-tunnel"))

	const migID = "mig-commit-1"
	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2", Platform: "linux/amd64"},
		ProtocolVersion: ProtocolVersionV2,
		MigrationID:     migID,
		AdoptedServices: []AdoptedServiceInfo{{ServiceID: "svc-echo", PID: 1001, Port: echoPort}},
	}, echoAddr)
	defer v2.close()
	v2.waitAck(t, MigrationStatePending)

	_, err = h.hub.CandidateReady(context.Background(), migID)
	must(t, err)

	must(t, h.hub.CommitMigration(migID))
	ev := h.waitEvent(t, HubEventPeerConnected)
	if ev.NodeID != paired.NodeID {
		t.Fatalf("unexpected connected event: %+v", ev)
	}
	commitAck := v2.waitAck(t, MigrationStateCommitted)
	if !commitAck.OK {
		t.Fatalf("expected commit ok ack, got %+v", commitAck)
	}

	select {
	case <-v1.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old v1 peer did not close after commit")
	}
	if v1Peer.Connected() {
		t.Fatal("old v1 peer still marked connected after commit")
	}
	activePeer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("no active peer after commit")
	}
	v2Peer, isV2 := activePeer.(ControlV2Peer)
	if !isV2 || v2Peer.ProtocolVersion() != ProtocolVersionV2 {
		t.Fatalf("expected ControlV2Peer v2 after commit, got %T", activePeer)
	}
	var res map[string]string
	must(t, activePeer.Call(context.Background(), "echo", map[string]string{"gen": "v2"}, &res))
	if res["gen"] != "v2" {
		t.Fatalf("unexpected v2 RPC response: %+v", res)
	}

	assertEchoOnConn(t, preConn, []byte("existing-stream-survives-commit"))

	for range 2 {
		status, exists := h.hub.MigrationStatus(migID)
		if !exists || status.State != MigrationStateCommitted || status.NodeID != paired.NodeID || len(status.AdoptedServices) != 1 {
			t.Fatalf("unexpected migration status: exists=%v status=%+v", exists, status)
		}
	}
	must(t, h.hub.CommitMigration(migID))

	v1Before := v1.tunnelCount.Load()
	payload := make([]byte, 256*1024+37)
	for i := range payload {
		payload[i] = byte(i*17 + 3)
	}
	postConn := dialLocalEcho(t, tunInfo.LocalPort)
	assertEchoOnConn(t, postConn, payload)
	if v2.tunnelCount.Load() != 1 || v1.tunnelCount.Load() != v1Before {
		t.Fatalf("expected post-commit tunnel routed to v2; v1=%d v2=%d", v1.tunnelCount.Load(), v2.tunnelCount.Load())
	}
}

func TestControlV2_TimeoutAndAbortRollbackPreservesV1(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)
	echoAddr, echoPort := startEchoServer(t)

	v1 := startV1TestNode(t, h, cert, paired.NodeID, echoAddr)
	defer v1.close()
	v1Peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("v1 peer missing")
	}
	tunInfo, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-echo", RemotePort: echoPort,
	})
	must(t, err)
	h.waitEvent(t, HubEventTunnelOpened)

	const timeoutMigID = "mig-timeout-1"
	v2Timeout := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:       NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		MigrationID:        timeoutMigID,
		CandidateTimeoutMs: 80,
	}, echoAddr)
	defer v2Timeout.close()
	v2Timeout.waitAck(t, MigrationStatePending)

	select {
	case <-v2Timeout.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for candidate timeout close")
	}
	if status, ok := h.hub.MigrationStatus(timeoutMigID); !ok || status.State != MigrationStateTimedOut {
		t.Fatalf("expected timed_out status, got ok=%v status=%+v", ok, status)
	}

	const abortMigID = "mig-abort-1"
	v2Abort := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		MigrationID:  abortMigID,
	}, echoAddr)
	defer v2Abort.close()
	v2Abort.waitAck(t, MigrationStatePending)
	_, err = h.hub.CandidateReady(context.Background(), abortMigID)
	must(t, err)
	must(t, h.hub.AbortMigration(abortMigID))

	select {
	case <-v2Abort.done:
	case <-time.After(2 * time.Second):
		t.Fatal("aborted candidate did not close")
	}
	if status, ok := h.hub.MigrationStatus(abortMigID); !ok || status.State != MigrationStateAborted {
		t.Fatalf("expected aborted status, got ok=%v status=%+v", ok, status)
	}

	assertNoPeerLifecycleEvents(t, h.events, 100*time.Millisecond)

	cur, ok := h.hub.Peer(paired.NodeID)
	if !ok || cur != v1Peer || !v1Peer.Connected() {
		t.Fatalf("v1 peer disturbed after rollback: ok=%v same=%v connected=%v", ok, cur == v1Peer, v1Peer.Connected())
	}
	var res map[string]int
	must(t, v1Peer.Call(context.Background(), "echo", map[string]int{"alive": 1}, &res))
	if res["alive"] != 1 {
		t.Fatalf("unexpected v1 RPC result: %+v", res)
	}
	conn := dialLocalEcho(t, tunInfo.LocalPort)
	assertEchoOnConn(t, conn, []byte("v1-still-serving-after-rollback"))
}

func TestControlV2_RevokeNodeKillsBothActiveAndCandidate(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)

	v1 := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1.close()
	v1Peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("v1 peer missing")
	}

	const migID = "mig-revoke-1"
	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		MigrationID:  migID,
	}, "")
	defer v2.close()
	v2.waitAck(t, MigrationStatePending)
	_, err := h.hub.CandidateReady(context.Background(), migID)
	must(t, err)

	must(t, h.hub.RevokeNode(paired.NodeID))
	h.waitEvent(t, HubEventPeerDisconnected)

	select {
	case <-v1.done:
	case <-time.After(2 * time.Second):
		t.Fatal("active v1 peer did not close on revoke")
	}
	select {
	case <-v2.done:
	case <-time.After(2 * time.Second):
		t.Fatal("candidate v2 peer did not close on revoke")
	}
	if v1Peer.Connected() {
		t.Fatal("v1 peer still connected after revoke")
	}
	if _, ok := h.hub.Peer(paired.NodeID); ok {
		t.Fatal("revoked node still present in active peers")
	}
	if status, ok := h.hub.MigrationStatus(migID); !ok || status.State != MigrationStateAborted {
		t.Fatalf("expected revoked candidate status=aborted, got ok=%v status=%+v", ok, status)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := DialControlV2(ctx, h.hub.Addr(), h.clientTLSConfig(cert))
	must(t, err)
	defer conn.Close()
	helloData, _ := json.Marshal(ControlV2Hello{NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID}})
	_ = WriteControlV2Frame(conn, ControlV2Frame{Type: ControlV2FrameHello, Data: helloData})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ReadControlV2Frame(conn); err == nil {
		t.Fatal("revoked v2 certificate was unexpectedly accepted")
	}
	if _, ok := h.hub.Peer(paired.NodeID); ok {
		t.Fatal("revoked v2 reconnect registered peer")
	}
}

func TestControlV2_CommitRejectedWhenExpectedOldPeerChanged(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)

	v1First := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1First.close()
	p1, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("p1 missing")
	}

	const migID = "mig-stale-old"
	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		MigrationID:  migID,
	}, "")
	defer v2.close()
	v2.waitAck(t, MigrationStatePending)
	_, err := h.hub.CandidateReady(context.Background(), migID)
	must(t, err)

	v1First.close()
	h.waitEvent(t, HubEventPeerDisconnected)

	v1Second := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1Second.close()
	p2, ok := h.hub.Peer(paired.NodeID)
	if !ok || p2 == p1 {
		t.Fatalf("expected fresh v1 peer pointer p2 != p1 (ok=%v same=%v)", ok, p2 == p1)
	}

	err = h.hub.CommitMigration(migID)
	if !errors.Is(err, ErrMigrationPeerMismatch) {
		t.Fatalf("expected ErrMigrationPeerMismatch, got %v", err)
	}
	select {
	case <-v2.done:
	case <-time.After(2 * time.Second):
		t.Fatal("rejected candidate did not close")
	}
	if status, ok := h.hub.MigrationStatus(migID); !ok || status.State != MigrationStateRejected {
		t.Fatalf("expected rejected status, got ok=%v status=%+v", ok, status)
	}

	cur, ok := h.hub.Peer(paired.NodeID)
	if !ok || cur != p2 || !p2.Connected() {
		t.Fatalf("replacement peer p2 was clobbered: ok=%v same=%v connected=%v", ok, cur == p2, p2.Connected())
	}
	var res map[string]string
	must(t, p2.Call(context.Background(), "echo", map[string]string{"peer": "p2"}, &res))
	if res["peer"] != "p2" {
		t.Fatalf("p2 RPC failed: %+v", res)
	}
}

// Regression test for POC-2 Bug #1: after CommitMigration (both while v2 is active
// and after v2 briefly disconnects), stale v1 reconnects MUST be rejected without
// clobbering or disconnecting the v2 peer, and RollbackNodeProtocol / RevokeNode
// clear the v2 fence cleanly.
func TestControlV2_V1ReconnectFencedAfterCommitUntilRollbackOrRevoke(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)

	v1 := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1.close()

	const migID = "mig-fence-1"
	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		ProtocolVersion: ProtocolVersionV2,
		MigrationID:     migID,
	}, "")
	defer v2.close()
	v2.waitAck(t, MigrationStatePending)
	_, err := h.hub.CandidateReady(context.Background(), migID)
	must(t, err)
	must(t, h.hub.CommitMigration(migID))
	h.waitEvent(t, HubEventPeerConnected)
	v2.waitAck(t, MigrationStateCommitted)

	v2Peer, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("expected committed v2 peer")
	}

	// 1. While v2 is connected, stale v1 reconnect must be rejected and leave v2 intact.
	h.assertControlRejected(t, &cert, "stale v1 reconnect was accepted while v2 peer was active")
	assertNoPeerLifecycleEvents(t, h.events, 100*time.Millisecond)
	cur, ok := h.hub.Peer(paired.NodeID)
	if !ok || cur != v2Peer || !v2Peer.Connected() {
		t.Fatalf("v2 peer disturbed by stale v1 reconnect: ok=%v same=%v connected=%v", ok, cur == v2Peer, v2Peer.Connected())
	}
	var echoRes map[string]string
	must(t, v2Peer.Call(context.Background(), "echo", map[string]string{"ok": "yes"}, &echoRes))
	if echoRes["ok"] != "yes" {
		t.Fatalf("v2 RPC failed after rejected v1 reconnect: %+v", echoRes)
	}

	// 2. After v2 briefly disconnects, stale v1 reconnect must STILL be rejected by v2Fenced.
	v2.close()
	h.waitEvent(t, HubEventPeerDisconnected)
	h.assertControlRejected(t, &cert, "stale v1 reconnect was accepted after committed v2 briefly disconnected")
	if _, ok := h.hub.Peer(paired.NodeID); ok {
		t.Fatal("stale v1 registered peer while node remained v2-fenced")
	}

	// 3. Explicit RollbackNodeProtocol clears v2Fenced and allows fresh v1 connection.
	must(t, h.hub.RollbackNodeProtocol(paired.NodeID))
	v1RolledBack := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1RolledBack.close()
	if cur, ok := h.hub.Peer(paired.NodeID); !ok || cur.(*nodePeer).ProtocolVersion() != ProtocolVersion {
		t.Fatalf("expected rolled-back v1 peer online, got ok=%v peer=%T", ok, cur)
	}

	// 4. Direct v2 attach re-fences node, and RevokeNode clears the fence for re-issued credentials.
	v2Direct := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2-direct"},
		ProtocolVersion: ProtocolVersionV2,
	}, "")
	defer v2Direct.close()
	h.waitEvent(t, HubEventPeerConnected)
	h.assertControlRejected(t, &cert, "v1 reconnect was accepted after direct v2 attach")

	must(t, h.hub.RevokeNode(paired.NodeID))
	h.waitEvent(t, HubEventPeerDisconnected)
	h.assertControlRejected(t, &cert, "revoked cert accepted")

	reissued, err := h.hub.ca.issueNode(paired.NodeID)
	must(t, err)
	reissuedCert, err := tls.X509KeyPair(reissued.CertPEM, reissued.KeyPEM)
	must(t, err)
	v1Fresh := startV1TestNode(t, h, reissuedCert, paired.NodeID, "")
	defer v1Fresh.close()
	if _, ok := h.hub.Peer(paired.NodeID); !ok {
		t.Fatal("expected re-issued node to connect cleanly as v1 after RevokeNode cleared v2Fenced")
	}
}

func TestControlV2_RollbackNodeProtocolClosesActiveV2Peer(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)

	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		ProtocolVersion: ProtocolVersionV2,
	}, "")
	defer v2.close()
	h.waitEvent(t, HubEventPeerConnected)

	must(t, h.hub.RollbackNodeProtocol(paired.NodeID))
	h.waitEvent(t, HubEventPeerDisconnected)
	select {
	case <-v2.done:
	case <-time.After(2 * time.Second):
		t.Fatal("active v2 peer did not close during RollbackNodeProtocol")
	}

	v1 := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1.close()
	if peer, ok := h.hub.Peer(paired.NodeID); !ok || peer.(*nodePeer).ProtocolVersion() != ProtocolVersion {
		t.Fatalf("expected v1 peer online after explicit rollback, got ok=%v peer=%T", ok, peer)
	}
}
