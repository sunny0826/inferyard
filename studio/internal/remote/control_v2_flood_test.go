package remote

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestControlV2_ProgressFloodDoesNotBlockRPCCancelHeartbeat(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)
	echoAddr, echoPort := startEchoServer(t)

	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2-direct", Platform: "linux/amd64"},
		ProtocolVersion: ProtocolVersionV2,
	}, echoAddr)
	defer v2.close()
	h.waitEvent(t, HubEventPeerConnected)

	peerRaw, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("direct v2 peer not registered")
	}
	v2Peer, ok := peerRaw.(*controlV2Peer)
	if !ok {
		t.Fatalf("expected *controlV2Peer, got %T", peerRaw)
	}

	tunInfo, err := h.hub.OpenTunnel(context.Background(), OpenTunnelRequest{
		NodeID: paired.NodeID, ServiceID: "svc-flood", RemotePort: echoPort,
	})
	must(t, err)
	h.waitEvent(t, HubEventTunnelOpened)

	const totalFlood = 6000
	floodDone := make(chan struct{})
	go func() {
		defer close(floodDone)
		for i := range totalFlood {
			jobID := fmt.Sprintf("job-%d", i%2)
			data := json.RawMessage(fmt.Sprintf(`{"job_id":"%s","seq":%d}`, jobID, i))
			if !v2.sendLow(ControlV2Frame{
				Type: ControlV2FrameEvent, Event: EventJobProgress, Seq: uint64(i + 1), Data: data,
			}) {
				return
			}
		}
	}()

	started := time.Now()
	var opsWG sync.WaitGroup
	errCh := make(chan error, 32)

	for i := range 16 {
		opsWG.Add(1)
		go func(idx int) {
			defer opsWG.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = v2Peer.sendEvent(EventJobProgress, json.RawMessage(fmt.Sprintf(`{"job_id":"hub-out","i":%d}`, idx)), "hub-out")
			var res map[string]int
			if err := v2Peer.Call(ctx, "echo", map[string]int{"i": idx}, &res); err != nil {
				errCh <- fmt.Errorf("echo %d: %w", idx, err)
			} else if res["i"] != idx {
				errCh <- fmt.Errorf("echo %d mismatch: %v", idx, res)
			}
		}(i)
	}

	const cancelReqID = "req-cancel-flood-1"
	opsWG.Add(1)
	go func() {
		defer opsWG.Done()
		callDone := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			callDone <- v2Peer.CallWithID(ctx, cancelReqID, "slow_cancel", nil, nil)
		}()
		select {
		case <-v2.slowStarted:
		case <-time.After(2 * time.Second):
			errCh <- fmt.Errorf("slow_cancel never reached node")
			return
		}
		cancelCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		state, err := v2Peer.Cancel(cancelCtx, cancelReqID)
		if err != nil {
			errCh <- fmt.Errorf("Cancel failed: %w", err)
			return
		}
		if state != RPCStateCancelled {
			errCh <- fmt.Errorf("Cancel terminal state = %q, want %q", state, RPCStateCancelled)
			return
		}
		if got, ok := v2Peer.RequestState(cancelReqID); !ok || got != RPCStateCancelled {
			errCh <- fmt.Errorf("RequestState = (%q, %v), want (%q, true)", got, ok, RPCStateCancelled)
			return
		}
		var rpcErr *RPCError
		if err := <-callDone; !errors.As(err, &rpcErr) || rpcErr.Code != "cancelled" {
			errCh <- fmt.Errorf("CallWithID error = %v, want cancelled RPCError", err)
		}
	}()

	opsWG.Add(1)
	go func() {
		defer opsWG.Done()
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tunInfo.LocalPort), 2*time.Second)
		if err != nil {
			errCh <- fmt.Errorf("dial tunnel: %w", err)
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		msg := []byte("tunnel-echo-under-progress-flood")
		if _, err := conn.Write(msg); err != nil {
			errCh <- fmt.Errorf("tunnel write: %w", err)
			return
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, got); err != nil {
			errCh <- fmt.Errorf("tunnel read: %w", err)
			return
		}
		if string(got) != string(msg) {
			errCh <- fmt.Errorf("tunnel echo mismatch")
		}
	}()

	opsWG.Add(1)
	go func() {
		defer opsWG.Done()
		for range 5 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, err := v2Peer.Ping(ctx)
			cancel()
			if err != nil {
				errCh <- fmt.Errorf("Ping failed: %w", err)
				return
			}
		}
	}()

	opsWG.Wait()
	elapsed := time.Since(started)
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("control operations stalled during progress flood: %v", elapsed)
	}

	<-floodDone
	deadline := time.Now().Add(3 * time.Second)
	var stats ControlV2Stats
	for time.Now().Before(deadline) {
		stats = v2Peer.Stats()
		if stats.ReceivedProgress >= totalFlood {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if stats.ReceivedProgress < totalFlood {
		t.Fatalf("expected >=%d progress frames received, got %+v", totalFlood, stats)
	}
	if stats.CoalescedProgress+stats.DroppedProgress == 0 {
		t.Fatalf("expected coalesced/dropped progress > 0 under flood, got %+v", stats)
	}
	if stats.DeliveredProgress >= stats.ReceivedProgress {
		t.Fatalf("expected bounded delivered progress < received, got %+v", stats)
	}

	v2.sendHigh(ControlV2Frame{
		Type: ControlV2FrameEvent, Event: EventJobUpdated, Data: json.RawMessage(`{"job_id":"job-0","status":"done"}`),
	})
	evDeadline := time.NewTimer(2 * time.Second)
	defer evDeadline.Stop()
	for {
		select {
		case ev := <-h.events:
			if ev.Type == HubEventPeerEvent && ev.EventName == EventJobUpdated {
				return
			}
		case <-evDeadline.C:
			t.Fatal("critical job.updated event did not arrive after progress flood")
		}
	}
}

// Regression test for POC-2 Bug #2: CallWithID rejects duplicate request_ids across
// both live rpcCalls and historical rpcStates, and Cancel/RequestState always
// consult live rpcCalls before historical rpcStates.
func TestControlV2_DuplicateRequestIDRejectedAndLiveStatePrecedence(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)

	v2 := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo:    NodePeerInfo{NodeID: paired.NodeID, Hostname: "gpu-v2"},
		ProtocolVersion: ProtocolVersionV2,
	}, "")
	defer v2.close()
	h.waitEvent(t, HubEventPeerConnected)

	peerRaw, ok := h.hub.Peer(paired.NodeID)
	if !ok {
		t.Fatal("direct v2 peer missing")
	}
	v2Peer := peerRaw.(*controlV2Peer)

	// 1. Reusing a completed request_id returns ErrDuplicateRequestID.
	const doneID = "req-completed-dup"
	var echoRes map[string]string
	must(t, v2Peer.CallWithID(context.Background(), doneID, "echo", map[string]string{"k": "v"}, &echoRes))
	if got, ok := v2Peer.RequestState(doneID); !ok || got != RPCStateCompleted {
		t.Fatalf("expected completed state for %q, got (%q, %v)", doneID, got, ok)
	}
	if err := v2Peer.CallWithID(context.Background(), doneID, "echo", nil, nil); !errors.Is(err, ErrDuplicateRequestID) {
		t.Fatalf("reused completed request_id err = %v, want ErrDuplicateRequestID", err)
	}

	// 2. Reusing an in-flight or previously cancelled request_id returns ErrDuplicateRequestID.
	const cancelID = "req-cancelled-dup"
	callDone := make(chan error, 1)
	go func() {
		callDone <- v2Peer.CallWithID(context.Background(), cancelID, "slow_cancel", nil, nil)
	}()
	select {
	case <-v2.slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("slow_cancel did not start")
	}
	if err := v2Peer.CallWithID(context.Background(), cancelID, "echo", nil, nil); !errors.Is(err, ErrDuplicateRequestID) {
		t.Fatalf("duplicate in-flight request_id err = %v, want ErrDuplicateRequestID", err)
	}
	if got, ok := v2Peer.RequestState(cancelID); !ok || got != RPCStateRunning {
		t.Fatalf("expected running state for in-flight call, got (%q, %v)", got, ok)
	}
	state, err := v2Peer.Cancel(context.Background(), cancelID)
	must(t, err)
	if state != RPCStateCancelled {
		t.Fatalf("Cancel state = %q, want %q", state, RPCStateCancelled)
	}
	<-callDone
	if err := v2Peer.CallWithID(context.Background(), cancelID, "echo", nil, nil); !errors.Is(err, ErrDuplicateRequestID) {
		t.Fatalf("reused cancelled request_id err = %v, want ErrDuplicateRequestID", err)
	}

	// 3. Defense-in-depth: if rpcStates holds a stale entry alongside a live rpcCalls
	// entry, both RequestState and Cancel MUST inspect rpcCalls first.
	const shadowID = "req-shadow-live"
	shadowDone := make(chan error, 1)
	go func() {
		shadowDone <- v2Peer.CallWithID(context.Background(), shadowID, "slow_cancel", nil, nil)
	}()
	select {
	case <-v2.slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("shadow slow_cancel did not start")
	}
	v2Peer.pendingMu.Lock()
	v2Peer.rpcStates[shadowID] = RPCStateCompleted
	v2Peer.pendingMu.Unlock()

	if got, ok := v2Peer.RequestState(shadowID); !ok || got != RPCStateRunning {
		t.Fatalf("RequestState returned stale history (%q, %v), want live (%q, true)", got, ok, RPCStateRunning)
	}
	shadowState, err := v2Peer.Cancel(context.Background(), shadowID)
	must(t, err)
	if shadowState != RPCStateCancelled {
		t.Fatalf("Cancel returned stale history %q, want live %q", shadowState, RPCStateCancelled)
	}
	<-shadowDone
}

func TestControlV2_VerifyOnlyCandidateGuardsAndCodec(t *testing.T) {
	h := startTestHub(t)
	paired, cert := approvePairing(t, h)

	// VerifyOnly over INFERYARD_CONTROL 2 responds pong without registering a peer.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := DialControlV2(ctx, h.hub.Addr(), h.clientTLSConfig(cert))
	must(t, err)
	defer conn.Close()
	helloData, _ := json.Marshal(ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID},
		VerifyOnly:   true,
	})
	must(t, WriteControlV2Frame(conn, ControlV2Frame{Type: ControlV2FrameHello, Data: helloData}))
	must(t, WriteControlV2Frame(conn, ControlV2Frame{Type: ControlV2FramePing, RequestID: "probe-1"}))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	pong, err := ReadControlV2Frame(conn)
	must(t, err)
	if pong.Type != ControlV2FramePong || pong.RequestID != "probe-1" {
		t.Fatalf("unexpected verify_only response: %+v", pong)
	}
	if _, ok := h.hub.Peer(paired.NodeID); ok {
		t.Fatal("v2 verify_only probe registered peer")
	}

	// Candidate with no active peer must be rejected cleanly.
	v2NoOld := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID},
		MigrationID:  "mig-no-old",
	}, "")
	defer v2NoOld.close()
	ack := v2NoOld.waitAck(t, MigrationStateRejected)
	if ack.OK {
		t.Fatalf("expected rejected ack when no active peer exists, got %+v", ack)
	}
	select {
	case <-v2NoOld.done:
	case <-time.After(2 * time.Second):
		t.Fatal("rejected candidate with missing active peer did not close")
	}

	// Duplicate migration_id must be rejected without disturbing first candidate or active v1 peer.
	v1 := startV1TestNode(t, h, cert, paired.NodeID, "")
	defer v1.close()
	v2First := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID},
		MigrationID:  "mig-dup-1",
	}, "")
	defer v2First.close()
	v2First.waitAck(t, MigrationStatePending)

	v2Dup := startV2TestNode(t, h, cert, ControlV2Hello{
		NodePeerInfo: NodePeerInfo{NodeID: paired.NodeID},
		MigrationID:  "mig-dup-1",
	}, "")
	defer v2Dup.close()
	dupAck := v2Dup.waitAck(t, MigrationStateRejected)
	if dupAck.OK {
		t.Fatalf("expected rejected ack for duplicate migration_id, got %+v", dupAck)
	}
	if _, err := h.hub.CandidateReady(context.Background(), "mig-dup-1"); err != nil {
		t.Fatalf("first candidate disturbed by duplicate attempt: %v", err)
	}

	// Wire codec & DialTunnelV1 input guards.
	var wire bytes.Buffer
	wantAck := ControlV2MigrationAck{MigrationID: "mig-codec", State: MigrationStatePending, OK: true}
	must(t, WriteControlV2Frame(&wire, wantAck.Frame()))
	decoded, err := ReadControlV2Frame(&wire)
	must(t, err)
	if decoded.MigrationAck() != wantAck {
		t.Fatalf("codec round-trip mismatch: got %+v want %+v", decoded.MigrationAck(), wantAck)
	}
	if _, err := EncodeControlV2Frame(ControlV2Frame{}); err == nil {
		t.Fatal("expected error encoding frame without type")
	}
	var badHeader [4]byte
	binary.BigEndian.PutUint32(badHeader[:], uint32(MaxControlLineBytes+1))
	if _, err := ReadControlV2Frame(bytes.NewReader(badHeader[:])); err == nil {
		t.Fatal("expected error reading oversized frame length")
	}
	if _, err := DialTunnelV1(ctx, h.hub.Addr(), h.clientTLSConfig(cert), "bad\nstream"); err == nil {
		t.Fatal("expected DialTunnelV1 to reject invalid stream ID")
	}
}
