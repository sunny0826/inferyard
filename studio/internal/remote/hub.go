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

	pairing        *activePairing
	pairRequests   map[string]*pendingPairing
	pendingConns   map[net.Conn]struct{}
	peers          map[string]*nodePeer
	tunnels        map[string]*nodeTunnel
	pendingStreams map[string]*pendingTunnelStream
	hostRequests   map[string]*pendingHostKey
	sshSessions    map[string]*sshBridgeSession

	certMu       sync.Mutex
	certHostsKey string
	serverCert   tls.Certificate
	discoveryMu  sync.Mutex
	handshakeTTL time.Duration
}

func (h *hub) handshakeTimeout() time.Duration {
	if h.handshakeTTL > 0 {
		return h.handshakeTTL
	}
	return 15 * time.Second
}

func (h *hub) currentServerCertificate() (*tls.Certificate, error) {
	hosts := h.candidateHosts()
	key := strings.Join(hosts, "\x00")
	h.certMu.Lock()
	defer h.certMu.Unlock()
	if key == h.certHostsKey && len(h.serverCert.Certificate) > 0 {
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
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return fmt.Errorf("remote hub is closed")
	}
	if h.started {
		h.mu.Unlock()
		return nil
	}
	h.ctx, h.cancel = context.WithCancel(ctx)
	h.mu.Unlock()
	if _, err := h.currentServerCertificate(); err != nil {
		h.mu.Lock()
		h.cancel()
		h.mu.Unlock()
		return err
	}
	h.mu.Lock()
	baseListener, err := listenHub(h.cfg.ListenAddr)
	if err != nil {
		h.cancel()
		h.mu.Unlock()
		return fmt.Errorf("listen for remote hub: %w", err)
	}
	tlsConfig := &tls.Config{
		MinVersion:     tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return h.currentServerCertificate() },
		ClientAuth:     tls.RequestClientCert,
	}
	h.listener = baseListener
	h.muxHTTP = newChanListener(baseListener.Addr())
	if h.cfg.HTTPJoinAddr != "" {
		httpLn, err := net.Listen("tcp", h.cfg.HTTPJoinAddr)
		if err != nil {
			_ = h.muxHTTP.Close()
			_ = baseListener.Close()
			h.cancel()
			h.mu.Unlock()
			return fmt.Errorf("listen for pairing HTTP: %w", err)
		}
		h.httpLn = httpLn
	}
	h.httpSrv = &http.Server{Handler: h.joinHTTPHandler(), ReadHeaderTimeout: 10 * time.Second}
	h.udpConn = listenDiscoveryUDP(h.cfg.UDPJoinAddr, baseListener.Addr().String())
	h.started = true
	h.wg.Add(2)
	go h.acceptRawLoop(baseListener, tlsConfig, h.muxHTTP)
	go func() {
		defer h.wg.Done()
		_ = h.httpSrv.Serve(h.muxHTTP)
	}()
	if h.httpLn != nil {
		httpLn := h.httpLn
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			_ = h.httpSrv.Serve(httpLn)
		}()
	}
	if h.udpConn != nil {
		udpConn := h.udpConn
		h.wg.Add(1)
		go h.serveDiscoveryUDP(udpConn)
	}
	h.mu.Unlock()
	return nil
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
	listener, muxHTTP, httpLn, httpSrv, udpConn := h.listener, h.muxHTTP, h.httpLn, h.httpSrv, h.udpConn
	peers := make([]*nodePeer, 0, len(h.peers))
	for _, peer := range h.peers {
		peers = append(peers, peer)
	}
	tunnels := make([]*nodeTunnel, 0, len(h.tunnels))
	for _, tunnel := range h.tunnels {
		tunnels = append(tunnels, tunnel)
	}
	streams := make([]*pendingTunnelStream, 0, len(h.pendingStreams))
	for _, stream := range h.pendingStreams {
		streams = append(streams, stream)
	}
	h.pendingStreams = make(map[string]*pendingTunnelStream)
	pairings := make([]*pendingPairing, 0, len(h.pairRequests))
	for _, request := range h.pairRequests {
		pairings = append(pairings, request)
	}
	hostKeys := make([]*pendingHostKey, 0, len(h.hostRequests))
	for _, request := range h.hostRequests {
		hostKeys = append(hostKeys, request)
	}
	sshSessions := make([]*sshBridgeSession, 0, len(h.sshSessions))
	for _, session := range h.sshSessions {
		sshSessions = append(sshSessions, session)
	}
	pendingConns := make([]net.Conn, 0, len(h.pendingConns))
	for conn := range h.pendingConns {
		pendingConns = append(pendingConns, conn)
	}
	h.pendingConns = nil
	h.mu.Unlock()

	for _, conn := range pendingConns {
		_ = conn.Close()
	}
	if listener != nil {
		_ = listener.Close()
	}
	if muxHTTP != nil {
		_ = muxHTTP.Close()
	}
	if udpConn != nil {
		_ = udpConn.Close()
	}
	if httpSrv != nil {
		_ = httpSrv.Close()
	}
	if httpLn != nil {
		_ = httpLn.Close()
	}
	for _, stream := range streams {
		stream.close()
	}
	for _, request := range pairings {
		request.finish(pairingResult{err: ErrPairingExpired})
	}
	for _, request := range hostKeys {
		request.finish(ErrHostKeyRejected)
	}
	for _, peer := range peers {
		_ = peer.Close()
	}
	for _, tunnel := range tunnels {
		_ = tunnel.close()
	}
	for _, session := range sshSessions {
		_ = session.close()
	}
	h.events.close()
	h.wg.Wait()
	return nil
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
	handshakeCtx, cancel := context.WithTimeout(context.Background(), timeout)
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
