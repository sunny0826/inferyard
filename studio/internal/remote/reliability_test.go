package remote

import (
	"context"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestEventBusShedsNoisyProgressAndEmitsResyncSentinel(t *testing.T) {
	var bus eventBus
	ch, unsub := bus.subscribe()
	defer unsub()

	// Flood noisy job progress events past buffer size; critical events must still fit.
	for i := range eventBusBufferSize * 2 {
		bus.emit(HubEvent{
			Type:      HubEventPeerEvent,
			NodeID:    "node-1",
			EventName: EventJobProgress,
			Reason:    string(rune('a' + (i % 26))),
		})
	}
	bus.emit(HubEvent{Type: HubEventPeerDisconnected, NodeID: "node-1"})

	var sawDisconnect bool
	var noisyCount int
	for len(ch) > 0 {
		ev := <-ch
		if isNoisyProgressEvent(ev) {
			noisyCount++
		}
		if ev.Type == HubEventPeerDisconnected && ev.NodeID == "node-1" {
			sawDisconnect = true
		}
	}
	if !sawDisconnect {
		t.Fatal("expected critical peer disconnected event to be delivered despite noisy progress flood")
	}
	if noisyCount > eventBusBufferSize/2 {
		t.Fatalf("expected noisy progress events capped at <= %d, got %d", eventBusBufferSize/2, noisyCount)
	}

	// Now flood critical events past buffer capacity and verify resync sentinel is emitted once.
	for range eventBusBufferSize + 10 {
		bus.emit(HubEvent{Type: HubEventPeerConnected, NodeID: "node-1"})
	}
	var resyncCount int
	for len(ch) > 0 {
		if ev := <-ch; ev.Type == HubEventResyncRequired {
			resyncCount++
		}
	}
	if resyncCount != 1 {
		t.Fatalf("expected exactly 1 HubEventResyncRequired sentinel on critical overflow, got %d", resyncCount)
	}

	// After draining, overflowSent resets so normal events flow again.
	bus.emit(HubEvent{Type: HubEventPeerDisconnected, NodeID: "node-2"})
	select {
	case ev := <-ch:
		if ev.Type != HubEventPeerDisconnected || ev.NodeID != "node-2" {
			t.Fatalf("unexpected event after drain: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event after drain")
	}
}

func TestHubCloseInterruptsIdleConnectionBeforePeek(t *testing.T) {
	hRaw, err := NewHub(HubConfig{
		DataDir:    t.TempDir(),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	h := hRaw.(*hub)
	if err := h.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Open a raw TCP connection and send nothing so the hub blocks inside reader.Peek(1).
	conn, err := net.DialTimeout("tcp", h.Addr(), 2*time.Second)
	if err != nil {
		_ = h.Close()
		t.Fatalf("dial hub: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Wait until the accepted connection is tracked in pendingConns.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		n := len(h.pendingConns)
		h.mu.RUnlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("hub.Close stalled on idle pre-Peek connection: %v", elapsed)
	}
}

func TestHubRefreshesExpiringServerCertificate(t *testing.T) {
	hRaw, err := NewHub(HubConfig{
		DataDir:    t.TempDir(),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	h := hRaw.(*hub)

	first, err := h.currentServerCertificate()
	if err != nil {
		t.Fatalf("first currentServerCertificate: %v", err)
	}
	if first.Leaf == nil {
		t.Fatal("expected Leaf populated on cached server certificate")
	}

	// Simulate cached cert entering the 24h expiry refresh window.
	h.certMu.Lock()
	leafCopy := *h.serverCert.Leaf
	leafCopy.NotAfter = time.Now().Add(1 * time.Hour)
	h.serverCert.Leaf = &leafCopy
	h.certMu.Unlock()

	refreshed, err := h.currentServerCertificate()
	if err != nil {
		t.Fatalf("refreshed currentServerCertificate: %v", err)
	}
	if refreshed.Leaf == nil || time.Until(refreshed.Leaf.NotAfter) <= serverCertRefreshMargin {
		t.Fatalf("expected freshly minted server cert with >24h remaining, got Leaf=%+v", refreshed.Leaf)
	}
	if parsed, err := x509.ParseCertificate(refreshed.Certificate[0]); err != nil || parsed.SerialNumber.Cmp(first.Leaf.SerialNumber) == 0 {
		t.Fatalf("expected new certificate serial after refresh (err=%v)", err)
	}
}

func TestWritePrivateFileAtomicPermissions(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ca.key")
	payload := []byte("super-secret-key-material\n")
	if err := writePrivateFile(target, payload); err != nil {
		t.Fatalf("writePrivateFile: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("unexpected content: %q", string(got))
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected no leftover temp files, got %d entries", len(entries))
	}
}
