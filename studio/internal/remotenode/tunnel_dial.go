package remotenode

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"inferyard/studio/internal/remote"
)

const defaultTunnelDialTimeout = 10 * time.Second

type tunnelTracker struct {
	receipts    *ReceiptStore
	tlsConfig   *tls.Config
	dialTimeout time.Duration

	mu         sync.Mutex
	closed     bool
	conns      map[net.Conn]struct{}
	portActive map[int]int
	portOpened map[int]int
	wg         sync.WaitGroup
}

func newTunnelTracker(receipts *ReceiptStore, tlsCfg *tls.Config, dialTimeout time.Duration) *tunnelTracker {
	if dialTimeout <= 0 {
		dialTimeout = defaultTunnelDialTimeout
	}
	return &tunnelTracker{
		receipts:    receipts,
		tlsConfig:   tlsCfg,
		dialTimeout: dialTimeout,
		conns:       make(map[net.Conn]struct{}),
		portActive:  make(map[int]int),
		portOpened:  make(map[int]int),
	}
}

func (t *tunnelTracker) portStats(port int) (int, int) {
	if t == nil || port <= 0 {
		return 0, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.portActive[port], t.portOpened[port]
}

func (t *tunnelTracker) beginPortStream(port int) func() {
	if t == nil || port <= 0 {
		return func() {}
	}
	t.mu.Lock()
	t.portActive[port]++
	t.portOpened[port]++
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		if t.portActive[port] > 1 {
			t.portActive[port]--
		} else {
			delete(t.portActive, port)
		}
		t.mu.Unlock()
	}
}

func (t *tunnelTracker) handleOpen(ctx context.Context, hubAddr string, frame remote.ControlV2Frame) {
	if frame.StreamID == "" || !t.receipts.AllowsTunnelPort(frame.TargetPort, frame.ServiceID) {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.wg.Add(1)
	t.mu.Unlock()

	go func() {
		defer t.wg.Done()
		t.runStream(ctx, hubAddr, frame)
	}()
}

func (t *tunnelTracker) runStream(ctx context.Context, hubAddr string, frame remote.ControlV2Frame) {
	dialCtx, cancel := context.WithTimeout(ctx, t.dialTimeout)
	defer cancel()

	localAddr := fmt.Sprintf("127.0.0.1:%d", frame.TargetPort)
	localConn, err := (&net.Dialer{Timeout: t.dialTimeout}).DialContext(dialCtx, "tcp", localAddr)
	if err != nil {
		return
	}
	hubConn, err := remote.DialTunnelV1(dialCtx, hubAddr, t.tlsConfig, frame.StreamID)
	if err != nil {
		_ = localConn.Close()
		return
	}
	if !t.track(localConn, hubConn) {
		return
	}
	defer t.untrack(localConn, hubConn)
	endPort := t.beginPortStream(frame.TargetPort)
	defer endPort()
	bridgeBidirectional(localConn, hubConn)
}

func (t *tunnelTracker) track(conns ...net.Conn) bool {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
		return false
	}
	for _, conn := range conns {
		t.conns[conn] = struct{}{}
	}
	t.mu.Unlock()
	return true
}

func (t *tunnelTracker) untrack(conns ...net.Conn) {
	for _, conn := range conns {
		_ = conn.Close()
	}
	t.mu.Lock()
	for _, conn := range conns {
		delete(t.conns, conn)
	}
	t.mu.Unlock()
}

func (t *tunnelTracker) closeAll() {
	t.mu.Lock()
	t.closed = true
	for conn := range t.conns {
		_ = conn.Close()
	}
	t.mu.Unlock()
	t.wg.Wait()
}

// drain stops accepting new tunnels and lets already-established data streams
// finish naturally unless ctx is cancelled, in which case remaining streams close.
func (t *tunnelTracker) drain(ctx context.Context) {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	done := make(chan struct{})
	go func() {
		t.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.closeAll()
	}
}

func bridgeBidirectional(local, hub net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(hub, local)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(local, hub)
		done <- struct{}{}
	}()
	<-done
	_ = local.Close()
	_ = hub.Close()
	<-done
}
