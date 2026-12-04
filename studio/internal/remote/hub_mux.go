package remote

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"
)

type peekConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *peekConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

type chanListener struct {
	addr      net.Addr
	conns     chan net.Conn
	closed    chan struct{}
	closeOnce sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{
		addr:   addr,
		conns:  make(chan net.Conn, 64),
		closed: make(chan struct{}),
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case conn, ok := <-l.conns:
		if !ok {
			return nil, net.ErrClosed
		}
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.closed)
		for {
			select {
			case conn := <-l.conns:
				if conn != nil {
					_ = conn.Close()
				}
			default:
				return
			}
		}
	})
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

func (l *chanListener) enqueue(conn net.Conn) {
	select {
	case <-l.closed:
		_ = conn.Close()
	default:
		select {
		case l.conns <- conn:
		case <-l.closed:
			_ = conn.Close()
		default:
			_ = conn.Close()
		}
	}
}

func (h *hub) acceptRawLoop(base net.Listener, tlsConfig *tls.Config, httpSink *chanListener) {
	defer h.wg.Done()
	for {
		raw, err := base.Accept()
		if err != nil {
			if !h.isClosed() && !errors.Is(err, net.ErrClosed) {
				continue
			}
			return
		}
		h.wg.Add(1)
		go func(conn net.Conn) {
			defer h.wg.Done()
			h.routeIncomingConn(conn, tlsConfig, httpSink)
		}(raw)
	}
}

func (h *hub) routeIncomingConn(raw net.Conn, tlsConfig *tls.Config, httpSink *chanListener) {
	reader := bufio.NewReaderSize(raw, 4096)
	_ = raw.SetReadDeadline(time.Now().Add(10 * time.Second))
	first, err := reader.Peek(1)
	if err != nil {
		_ = raw.Close()
		return
	}
	_ = raw.SetReadDeadline(time.Time{})
	wrapped := &peekConn{Conn: raw, reader: reader}
	// TLS record type 0x16 = Handshake (ClientHello); ASCII letters route to plain HTTP join handler.
	if first[0] == 0x16 {
		h.handleConnection(tls.Server(wrapped, tlsConfig))
		return
	}
	if httpSink == nil {
		_ = wrapped.Close()
		return
	}
	httpSink.enqueue(wrapped)
}

type discoveryProbe struct {
	Magic string `json:"magic"`
	Nonce string `json:"nonce"`
	MAC   string `json:"mac"`
}

type discoveryOffer struct {
	Magic     string   `json:"magic"`
	Nonce     string   `json:"nonce"`
	HubPort   int      `json:"hub_port"`
	HubAddrs  []string `json:"hub_addrs"`
	CASha256  string   `json:"ca_sha256"`
	MAC       string   `json:"mac"`
}

const (
	discoveryScryptN     = 32768
	discoveryScryptR     = 8
	discoveryScryptP     = 1
	discoveryScryptDkLen = 32
)

func discoveryMACKey(code, nonce string) ([]byte, error) {
	return scrypt.Key([]byte(code), []byte("inferyard:discover:v1:"+nonce), discoveryScryptN, discoveryScryptR, discoveryScryptP, discoveryScryptDkLen)
}

func discoveryProbeMACWithKey(key []byte, nonce string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("discover:" + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func discoveryOfferMACWithKey(key []byte, nonce, caSha256 string, hubAddrs []string) string {
	mac := hmac.New(sha256.New, key)
	msg := fmt.Sprintf("offer:%s:%s:%s", nonce, strings.ToLower(strings.TrimSpace(caSha256)), strings.Join(hubAddrs, ","))
	_, _ = mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func discoveryProbeMAC(code, nonce string) string {
	key, err := discoveryMACKey(code, nonce)
	if err != nil {
		return ""
	}
	return discoveryProbeMACWithKey(key, nonce)
}

func discoveryOfferMAC(code, nonce, caSha256 string, hubAddrs []string) string {
	key, err := discoveryMACKey(code, nonce)
	if err != nil {
		return ""
	}
	return discoveryOfferMACWithKey(key, nonce, caSha256, hubAddrs)
}

func validDiscoveryNonce(nonce string) bool {
	if len(nonce) < 16 || len(nonce) > 64 {
		return false
	}
	for _, r := range nonce {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func (h *hub) verifyAndBuildDiscoveryOffer(nonce, macHex string) (discoveryOffer, bool) {
	if !validDiscoveryNonce(nonce) {
		return discoveryOffer{}, false
	}
	macLower := strings.ToLower(strings.TrimSpace(macHex))
	probeKey := ""
	if len(macLower) <= 128 {
		probeKey = nonce + ":" + macLower
	}
	h.discoveryMu.Lock()
	defer h.discoveryMu.Unlock()
	active, session, ok := h.activePairingHandle()
	if !ok {
		return discoveryOffer{}, false
	}
	if h.hasFailedDiscoveryProbe(active, probeKey) {
		return discoveryOffer{}, false
	}
	key, err := discoveryMACKey(session.Code, nonce)
	if err != nil {
		return discoveryOffer{}, false
	}
	wantMAC := discoveryProbeMACWithKey(key, nonce)
	if !hmac.Equal([]byte(macLower), []byte(wantMAC)) {
		h.recordDiscoveryFailure(active, probeKey)
		return discoveryOffer{}, false
	}
	if !h.isActivePairing(active) {
		return discoveryOffer{}, false
	}
	port := listenerPort(h.Addr())
	if port == 0 {
		return discoveryOffer{}, false
	}
	addrs := h.candidateAddresses(port)
	caSha := h.CASha256()
	return discoveryOffer{
		Magic:    DiscoveryMagic,
		Nonce:    nonce,
		HubPort:  port,
		HubAddrs: addrs,
		CASha256: caSha,
		MAC:      discoveryOfferMACWithKey(key, nonce, caSha, addrs),
	}, true
}

func listenDiscoveryUDP(explicitAddr, tcpAddr string) net.PacketConn {
	if explicitAddr != "" {
		conn, err := net.ListenPacket("udp4", explicitAddr)
		if err == nil {
			return conn
		}
		return nil
	}
	host, port, err := net.SplitHostPort(tcpAddr)
	if err != nil || port == "" {
		return nil
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && ip.IsLoopback() {
		if conn, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", port)); err == nil {
			return conn
		}
		return nil
	}
	// Prefer DefaultHubPort on UDP even when TCP fell back to another port so zero-IP
	// `inferyard join <CODE>` still discovers the actual Hub TCP port in the signed offer.
	defaultUDP := net.JoinHostPort("", fmt.Sprint(DefaultHubPort))
	if conn, err := net.ListenPacket("udp4", defaultUDP); err == nil {
		return conn
	}
	if port != fmt.Sprint(DefaultHubPort) {
		if conn, err := net.ListenPacket("udp4", net.JoinHostPort("", port)); err == nil {
			return conn
		}
	}
	return nil
}

func (h *hub) serveDiscoveryUDP(conn net.PacketConn) {
	defer h.wg.Done()
	buf := make([]byte, 2048)
	for {
		n, remoteAddr, err := conn.ReadFrom(buf)
		if err != nil {
			if !h.isClosed() && !errors.Is(err, net.ErrClosed) {
				continue
			}
			return
		}
		var probe discoveryProbe
		if err := json.Unmarshal(buf[:n], &probe); err != nil || probe.Magic != DiscoveryMagic {
			continue
		}
		offer, ok := h.verifyAndBuildDiscoveryOffer(probe.Nonce, probe.MAC)
		if !ok {
			continue
		}
		encoded, err := json.Marshal(offer)
		if err != nil {
			continue
		}
		_, _ = conn.WriteTo(encoded, remoteAddr)
	}
}
