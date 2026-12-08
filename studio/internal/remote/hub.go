package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type hub struct {
	cfg HubConfig
	ca  *certificateAuthority

	mu       sync.RWMutex
	listener net.Listener
	muxHTTP  *chanListener
	httpLn   net.Listener
	httpSrv  *http.Server
	udpConn  net.PacketConn
	started  bool
	closed   bool
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	events   eventBus

	pairing          *activePairing
	pairRequests     map[string]*pendingPairing
	pendingConns     map[net.Conn]struct{}
	peers            map[string]controlPeer
	candidates       map[string]*candidatePeer
	migrationResults map[string]MigrationResult
	migrationOrder   []string
	v2Fenced         map[string]struct{}
	tunnels          map[string]*nodeTunnel
	pendingStreams   map[string]*pendingTunnelStream

	certMu       sync.Mutex
	startMu      sync.Mutex
	certHostsKey string
	serverCert   tls.Certificate
	discoveryMu  sync.Mutex
	handshakeTTL time.Duration
	candidateTTL time.Duration
}

func (h *hub) handshakeTimeout() time.Duration {
	if h.handshakeTTL > 0 {
		return h.handshakeTTL
	}
	return 15 * time.Second
}

const serverCertRefreshMargin = 24 * time.Hour

func (h *hub) currentServerCertificate() (*tls.Certificate, error) {
	hosts := h.candidateHosts()
	key := strings.Join(hosts, "\x00")
	h.certMu.Lock()
	defer h.certMu.Unlock()
	if key == h.certHostsKey && len(h.serverCert.Certificate) > 0 &&
		h.serverCert.Leaf != nil && time.Until(h.serverCert.Leaf.NotAfter) > serverCertRefreshMargin {
		cert := h.serverCert
		return &cert, nil
	}
	certificate, err := h.ca.serverCertificate(hosts)
	if err != nil {
		return nil, err
	}
	h.certHostsKey = key
	h.serverCert = certificate
	return &certificate, nil
}

func (h *hub) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h.startMu.Lock()
	defer h.startMu.Unlock()
	startCtx, cancel, alreadyStarted, err := h.beginStart(ctx)
	if err != nil || alreadyStarted {
		return err
	}
	if _, err := h.currentServerCertificate(); err != nil {
		cancel()
		return err
	}
	return h.finishStart(startCtx, cancel)
}

func (h *hub) beginStart(ctx context.Context) (context.Context, context.CancelFunc, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, false, fmt.Errorf("remote hub is closed")
	}
	if h.started {
		return nil, nil, true, nil
	}
	startCtx, cancel := context.WithCancel(ctx)
	h.ctx, h.cancel = startCtx, cancel
	return startCtx, cancel, false, nil
}

func (h *hub) finishStart(_ context.Context, cancel context.CancelFunc) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		cancel()
		return fmt.Errorf("remote hub is closed")
	}
	if h.started {
		return nil
	}
	baseListener, err := listenHub(h.cfg.ListenAddr)
	if err != nil {
		cancel()
		return fmt.Errorf("listen for remote hub: %w", err)
	}
	muxHTTP := newChanListener(baseListener.Addr())
	httpLn, err := h.listenOptionalHTTPJoin()
	if err != nil {
		_ = muxHTTP.Close()
		_ = baseListener.Close()
		cancel()
		return err
	}
	h.listener = baseListener
	h.muxHTTP = muxHTTP
	h.httpLn = httpLn
	h.httpSrv = &http.Server{Handler: h.joinHTTPHandler(), ReadHeaderTimeout: 10 * time.Second}
	h.udpConn = listenDiscoveryUDP(h.cfg.UDPJoinAddr, baseListener.Addr().String())
	h.started = true
	h.launchAcceptLoopsLocked(baseListener, muxHTTP, httpLn)
	return nil
}

func (h *hub) listenOptionalHTTPJoin() (net.Listener, error) {
	if h.cfg.HTTPJoinAddr == "" {
		return nil, nil
	}
	httpLn, err := net.Listen("tcp", h.cfg.HTTPJoinAddr)
	if err != nil {
		return nil, fmt.Errorf("listen for pairing HTTP: %w", err)
	}
	return httpLn, nil
}

func (h *hub) launchAcceptLoopsLocked(baseListener net.Listener, muxHTTP *chanListener, httpLn net.Listener) {
	tlsConfig := &tls.Config{
		MinVersion:     tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return h.currentServerCertificate() },
		ClientAuth:     tls.RequestClientCert,
	}
	h.wg.Add(1)
	go h.acceptRawLoop(baseListener, tlsConfig, muxHTTP)
	h.wg.Go(func() { _ = h.httpSrv.Serve(muxHTTP) })
	if httpLn != nil {
		h.wg.Go(func() { _ = h.httpSrv.Serve(httpLn) })
	}
	if h.udpConn != nil {
		udpConn := h.udpConn
		h.wg.Add(1)
		go h.serveDiscoveryUDP(udpConn)
	}
}

func listenHub(addr string) (net.Listener, error) {
	if addr != "" {
		return net.Listen("tcp", addr)
	}
	listener, defaultErr := net.Listen("tcp", fmt.Sprintf(":%d", DefaultHubPort))
	if defaultErr == nil {
		return listener, nil
	}
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, errors.Join(defaultErr, err)
	}
	return listener, nil
}

type hubCloseSnapshot struct {
	listener     net.Listener
	muxHTTP      *chanListener
	httpLn       net.Listener
	httpSrv      *http.Server
	udpConn      net.PacketConn
	peers        []controlPeer
	candidates   []*candidatePeer
	tunnels      []*nodeTunnel
	streams      []*pendingTunnelStream
	pairings     []*pendingPairing
	pendingConns []net.Conn
}

func (h *hub) snapshotCloseLocked() hubCloseSnapshot {
	snap := hubCloseSnapshot{
		listener:     h.listener,
		muxHTTP:      h.muxHTTP,
		httpLn:       h.httpLn,
		httpSrv:      h.httpSrv,
		udpConn:      h.udpConn,
		peers:        make([]controlPeer, 0, len(h.peers)),
		candidates:   make([]*candidatePeer, 0, len(h.candidates)),
		tunnels:      make([]*nodeTunnel, 0, len(h.tunnels)),
		streams:      make([]*pendingTunnelStream, 0, len(h.pendingStreams)),
		pairings:     make([]*pendingPairing, 0, len(h.pairRequests)),
		pendingConns: make([]net.Conn, 0, len(h.pendingConns)),
	}
	for _, peer := range h.peers {
		snap.peers = append(snap.peers, peer)
	}
	for id, candidate := range h.candidates {
		if candidate.timer != nil {
			candidate.timer.Stop()
		}
		snap.candidates = append(snap.candidates, candidate)
		delete(h.candidates, id)
	}
	for _, tunnel := range h.tunnels {
		snap.tunnels = append(snap.tunnels, tunnel)
	}
	for _, stream := range h.pendingStreams {
		snap.streams = append(snap.streams, stream)
	}
	h.pendingStreams = make(map[string]*pendingTunnelStream)
	for _, request := range h.pairRequests {
		snap.pairings = append(snap.pairings, request)
	}
	for conn := range h.pendingConns {
		snap.pendingConns = append(snap.pendingConns, conn)
	}
	h.pendingConns = nil
	h.v2Fenced = nil
	return snap
}

func (h *hub) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	if h.cancel != nil {
		h.cancel()
	}
	snap := h.snapshotCloseLocked()
	h.mu.Unlock()

	closeHubListeners(snap)
	closeHubSessions(snap)
	h.events.close()
	h.wg.Wait()
	return nil
}

func closeHubListeners(snap hubCloseSnapshot) {
	for _, conn := range snap.pendingConns {
		_ = conn.Close()
	}
	if snap.listener != nil {
		_ = snap.listener.Close()
	}
	if snap.muxHTTP != nil {
		_ = snap.muxHTTP.Close()
	}
	if snap.udpConn != nil {
		_ = snap.udpConn.Close()
	}
	if snap.httpSrv != nil {
		_ = snap.httpSrv.Close()
	}
	if snap.httpLn != nil {
		_ = snap.httpLn.Close()
	}
}

func closeHubSessions(snap hubCloseSnapshot) {
	for _, stream := range snap.streams {
		stream.close()
	}
	for _, request := range snap.pairings {
		request.finish(pairingResult{err: ErrPairingExpired})
	}
	for _, peer := range snap.peers {
		_ = peer.Close()
	}
	for _, candidate := range snap.candidates {
		_ = candidate.peer.Close()
	}
	for _, tunnel := range snap.tunnels {
		_ = tunnel.close()
	}
}

func (h *hub) Addr() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.listener == nil {
		return ""
	}
	return h.listener.Addr().String()
}

func (h *hub) HTTPJoinAddr() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.httpLn != nil {
		return h.httpLn.Addr().String()
	}
	if h.listener == nil {
		return ""
	}
	return h.listener.Addr().String()
}

func (h *hub) UDPAddr() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.udpConn == nil {
		return ""
	}
	return h.udpConn.LocalAddr().String()
}

func (h *hub) CASha256() string { return h.ca.sha256() }

func (h *hub) SubscribeEvents() (<-chan HubEvent, func()) { return h.events.subscribe() }

func (h *hub) trackPendingConn(conn net.Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	if h.pendingConns == nil {
		h.pendingConns = make(map[net.Conn]struct{})
	}
	h.pendingConns[conn] = struct{}{}
	return true
}

func (h *hub) untrackPendingConn(conn net.Conn) {
	h.mu.Lock()
	delete(h.pendingConns, conn)
	h.mu.Unlock()
}

func (h *hub) handleConnection(conn net.Conn) {
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		_ = conn.Close()
		return
	}
	if !h.trackPendingConn(tlsConn) {
		_ = tlsConn.Close()
		return
	}
	defer h.untrackPendingConn(tlsConn)
	timeout := h.handshakeTimeout()
	handshakeCtx, cancel := context.WithTimeout(h.context(), timeout)
	defer cancel()
	_ = tlsConn.SetDeadline(time.Now().Add(timeout))
	if err := tlsConn.HandshakeContext(handshakeCtx); err != nil {
		_ = tlsConn.Close()
		return
	}
	reader := bufio.NewReaderSize(tlsConn, 64*1024)
	line, err := readWireLine(reader, 256)
	if err != nil {
		_ = tlsConn.Close()
		return
	}
	switch strings.TrimSpace(string(line)) {
	case HandshakePairPrefix:
		h.handlePairing(tlsConn, reader)
	case HandshakeControlPrefix:
		h.handleControl(tlsConn, reader)
	case HandshakeControlV2Prefix:
		h.handleControlV2(tlsConn, reader)
	default:
		if strings.HasPrefix(string(line), HandshakeTunnelPrefix) {
			streamID := strings.TrimSpace(strings.TrimPrefix(string(line), HandshakeTunnelPrefix))
			h.handleTunnelStream(tlsConn, reader, streamID)
			return
		}
		_ = tlsConn.Close()
	}
}

func (h *hub) authenticatedNode(conn *tls.Conn) (string, error) {
	if err := conn.Handshake(); err != nil {
		return "", err
	}
	return h.ca.verifyPeer(conn.ConnectionState().PeerCertificates)
}

func (h *hub) isClosed() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.closed
}

func (h *hub) context() context.Context {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.ctx != nil {
		return h.ctx
	}
	return context.Background()
}
