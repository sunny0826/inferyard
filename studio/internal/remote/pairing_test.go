package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func (h *testHub) beginPairingWithTTL(t *testing.T, ttl time.Duration) (PairingSession, *tls.Conn, *bufio.Reader, PairingRequest) {
	t.Helper()
	session, err := h.hub.StartPairingSession(context.Background(), PairingSessionOptions{TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	conn, reader, request := h.requestPairing(t, session, "gpu-node")
	return session, conn, reader, request
}

func (h *testHub) requestPairing(t *testing.T, session PairingSession, hostname string) (*tls.Conn, *bufio.Reader, PairingRequest) {
	t.Helper()
	conn, reader := h.dialTLS(t, nil)
	if _, err := io.WriteString(conn, HandshakePairPrefix+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONLine(conn, pairHello{
		Code: session.Code, Hostname: hostname, OS: "linux", Arch: "amd64",
		Platform: "linux/amd64", CLIVersion: "1.2.3", HardwareSummary: "Test GPU",
	}); err != nil {
		t.Fatal(err)
	}
	request := h.waitEvent(t, HubEventPairingRequested).Pairing
	if request == nil {
		t.Fatal("missing pairing request")
	}
	return conn, reader, *request
}

func TestPairingApprovalRechecksExpiry(t *testing.T) {
	h := startTestHub(t)
	_, _, reader, request := h.beginPairing(t)
	h.hub.mu.Lock()
	h.hub.pairing.session.ExpiresAt = time.Now().Add(-time.Second)
	h.hub.mu.Unlock()
	if _, err := h.hub.DecidePairing(PairingDecision{
		RequestID: request.RequestID, Option: PairingApprove,
	}); !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("approval error = %v", err)
	}
	response := decodePairingResponse(t, reader)
	if response.OK || response.Error != "pair_rejected" {
		t.Fatalf("expired approval response = %+v", response)
	}
	if requests := h.hub.PendingPairingRequests(); len(requests) != 0 {
		t.Fatalf("expired request remained pending: %+v", requests)
	}
}

func TestPairingApprovalConsumesCodeForOtherRequests(t *testing.T) {
	h := startTestHub(t)
	session, err := h.hub.StartPairingSession(context.Background(), PairingSessionOptions{TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	_, firstReader, first := h.requestPairing(t, session, "gpu-one")
	_, secondReader, second := h.requestPairing(t, session, "gpu-two")
	credentials, err := h.hub.DecidePairing(PairingDecision{RequestID: first.RequestID, Option: PairingApprove})
	if err != nil {
		t.Fatal(err)
	}
	firstResponse := decodePairingResponse(t, firstReader)
	if !firstResponse.OK || firstResponse.NodeID != credentials.NodeID {
		t.Fatalf("first response = %+v", firstResponse)
	}
	secondResponse := decodePairingResponse(t, secondReader)
	if secondResponse.OK || secondResponse.Error != "pair_rejected" {
		t.Fatalf("second response = %+v", secondResponse)
	}
	if _, err := h.hub.DecidePairing(PairingDecision{
		RequestID: second.RequestID, Option: PairingApprove,
	}); !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("second approval error = %v", err)
	}
	if _, ok := h.hub.ActivePairingSession(); ok {
		t.Fatal("approved pairing code remained active")
	}
	if requests := h.hub.PendingPairingRequests(); len(requests) != 0 {
		t.Fatalf("duplicate requests remained pending: %+v", requests)
	}
}

func TestPairingDisconnectRemovesPendingRequest(t *testing.T) {
	h := startTestHub(t)
	_, conn, _, request := h.beginPairing(t)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	event := h.waitEvent(t, HubEventPairingResolved)
	if event.Pairing == nil || event.Pairing.RequestID != request.RequestID || event.Reason != "peer_disconnected" {
		t.Fatalf("disconnect event = %+v", event)
	}
	if requests := h.hub.PendingPairingRequests(); len(requests) != 0 {
		t.Fatalf("disconnected request remained pending: %+v", requests)
	}
	if _, err := h.hub.DecidePairing(PairingDecision{
		RequestID: request.RequestID, Option: PairingApprove,
	}); !errors.Is(err, ErrPairingExpired) {
		t.Fatalf("disconnected approval error = %v", err)
	}
}

func TestCandidateHostsFiltersTUNVirtualBridgeLinkLocalDownAndNormalizesMDNS(t *testing.T) {
	ifaces := []candidateInterface{
		{name: "lo0", flags: net.FlagUp | net.FlagLoopback, addrs: []string{"127.0.0.1/8"}},
		{name: "en1", flags: 0, addrs: []string{"192.168.50.9/24"}},
		{name: "docker0", flags: net.FlagUp, addrs: []string{"172.17.0.1/16"}},
		{name: "bridge100", flags: net.FlagUp, addrs: []string{"192.168.64.1/24"}},
		{name: "vEthernet (WSL (Hyper-V firewall))", flags: net.FlagUp, addrs: []string{"172.24.0.1/20"}},
		{name: "vEthernet (Default Switch)", flags: net.FlagUp, addrs: []string{"172.28.16.1/20"}},
		{name: "vEthernet (External Switch)", flags: net.FlagUp, addrs: []string{"192.168.1.105/24"}},
		{name: "en0", flags: net.FlagUp, addrs: []string{
			"198.18.0.1/30",
			"198.19.10.2/24",
			"169.254.12.34/16",
			"192.0.2.10/24",
			"192.168.1.105/24",
			"192.168.1.105/24",
			"100.101.2.3/32",
			"8.8.4.4/32",
			"fe80::1/64",
		}},
	}
	got := collectCandidateHosts(ifaces, "XudongdeMac-Mini.local.")
	want := []string{"100.101.2.3", "192.168.1.105", "8.8.4.4", "XudongdeMac-Mini.local"}
	if !slices.Equal(got, want) {
		t.Fatalf("collectCandidateHosts(macOS) = %v, want %v", got, want)
	}
	if gotLinux := collectCandidateHosts(nil, "omarchy"); !slices.Equal(gotLinux, []string{"omarchy.local"}) {
		t.Fatalf("collectCandidateHosts(linux) = %v", gotLinux)
	}
	if gotFQDN := collectCandidateHosts(nil, "gpu01.corp.internal"); !slices.Equal(gotFQDN, []string{"gpu01.corp.internal"}) {
		t.Fatalf("collectCandidateHosts(fqdn) = %v", gotFQDN)
	}
	if gotEmpty := collectCandidateHosts(nil, ""); !slices.Equal(gotEmpty, []string{"127.0.0.1"}) {
		t.Fatalf("collectCandidateHosts(empty) = %v", gotEmpty)
	}
}

func TestHubRefreshesServerCertificateWhenCandidateHostsChange(t *testing.T) {
	h := startTestHub(t)
	h.hub.mu.Lock()
	h.hub.cfg.CandidateHosts = []string{"127.0.0.1", "localhost", "gpu-dynamic.local"}
	h.hub.mu.Unlock()
	conn, err := tls.Dial("tcp", h.hub.Addr(), &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: h.hub.ca.pool, ServerName: "gpu-dynamic.local",
	})
	if err != nil {
		t.Fatalf("dynamic SAN TLS dial failed: %v", err)
	}
	_ = conn.Close()
}

func TestSingleLineBootstrapCommandsMuxAndUDPDiscovery(t *testing.T) {
	rawHub, err := NewHub(HubConfig{
		DataDir:        t.TempDir(),
		ListenAddr:     "127.0.0.1:0",
		HTTPJoinAddr:   "", // Single-port HTTP + TLS multiplexing
		UDPJoinAddr:    "127.0.0.1:0",
		CandidateHosts: []string{"100.84.1.2", "192.168.1.105", "mac.local"},
		CLIVersion:     "1.2.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	h := rawHub.(*hub)
	if err := h.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if h.HTTPJoinAddr() != h.Addr() {
		t.Fatalf("expected single-port HTTPJoinAddr %q == Addr %q", h.HTTPJoinAddr(), h.Addr())
	}

	session, err := h.StartPairingSession(context.Background(), PairingSessionOptions{TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	wantFallbackCLI := fmt.Sprintf("inferyard join %s --hub 100.84.1.2:%d", session.FormattedCode, listenerPort(h.Addr()))
	if session.CLICommand != wantFallbackCLI {
		t.Fatalf("expected non-default UDP port fallback CLICommand %q, got %q", wantFallbackCLI, session.CLICommand)
	}
	if gotZeroIP := formatCandidateCLICommand("839-204", "192.168.1.105:48860", true); gotZeroIP != "inferyard join 839-204" {
		t.Fatalf("expected default UDP port zero-IP CLICommand, got %q", gotZeroIP)
	}
	if len(session.Candidates) != 3 {
		t.Fatalf("expected 3 single-host candidates, got %+v", session.Candidates)
	}
	if strings.Contains(session.UnixCommand, "||") || len(session.UnixCommand) > 64 {
		t.Fatalf("expected concise single-line UnixCommand, got %q (%d chars)", session.UnixCommand, len(session.UnixCommand))
	}
	if strings.Contains(session.WindowsCommand, "foreach") || len(session.WindowsCommand) > 60 {
		t.Fatalf("expected concise single-line WindowsCommand, got %q (%d chars)", session.WindowsCommand, len(session.WindowsCommand))
	}

	// Short path + User-Agent auto-detection over the same TCP port as TLS Hub.
	shortURL := fmt.Sprintf("http://%s/%s", h.Addr(), session.Code)
	unixResp, err := http.Get(shortURL)
	if err != nil {
		t.Fatal(err)
	}
	unixBody, _ := io.ReadAll(unixResp.Body)
	_ = unixResp.Body.Close()
	if unixResp.StatusCode != http.StatusOK || !strings.HasPrefix(string(unixBody), "#!/bin/sh") {
		t.Fatalf("unexpected short unix response: status=%d body=%q", unixResp.StatusCode, string(unixBody))
	}

	psReq, _ := http.NewRequest(http.MethodGet, shortURL, nil)
	psReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; WindowsPowerShell/5.1)")
	psResp, err := http.DefaultClient.Do(psReq)
	if err != nil {
		t.Fatal(err)
	}
	psBody, _ := io.ReadAll(psResp.Body)
	_ = psResp.Body.Close()
	if psResp.StatusCode != http.StatusOK || !strings.Contains(string(psBody), "$ErrorActionPreference") {
		t.Fatalf("unexpected PowerShell auto-detected response: status=%d body=%q", psResp.StatusCode, string(psBody))
	}

	// TLS 1.3 handshake still works on the exact same port!
	tlsConn, err := tls.Dial("tcp", h.Addr(), &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: h.ca.pool, ServerName: "mac.local",
	})
	if err != nil {
		t.Fatalf("TLS dial on multiplexed port failed: %v", err)
	}
	_ = tlsConn.Close()

	// UDP zero-IP discovery ignores wrong code and replies with HMAC offer for active code.
	clientUDP, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer clientUDP.Close()
	udpTarget, err := net.ResolveUDPAddr("udp4", h.UDPAddr())
	if err != nil {
		t.Fatal(err)
	}
	nonce := "0123456789abcdef0123456789abcdef"
	goodProbe, _ := json.Marshal(discoveryProbe{
		Magic: DiscoveryMagic,
		Nonce: nonce,
		MAC:   discoveryProbeMAC(session.Code, nonce),
	})
	if _, err := clientUDP.WriteTo(goodProbe, udpTarget); err != nil {
		t.Fatal(err)
	}
	_ = clientUDP.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, _, err := clientUDP.ReadFrom(buf)
	if err != nil {
		t.Fatalf("expected UDP discovery offer: %v", err)
	}
	var offer discoveryOffer
	if err := json.Unmarshal(buf[:n], &offer); err != nil {
		t.Fatal(err)
	}
	wantMAC := discoveryOfferMAC(session.Code, nonce, h.CASha256(), offer.HubAddrs)
	if offer.CASha256 != h.CASha256() || offer.MAC != wantMAC || len(offer.HubAddrs) != 3 {
		t.Fatalf("unexpected UDP discovery offer: %+v", offer)
	}
}

func TestJoinScriptsUseUVVersionFlagAndSingleJoinInvocation(t *testing.T) {
	session := PairingSession{
		Code:           "537234",
		CASha256:       strings.Repeat("a", 64),
		CandidateAddrs: []string{"192.168.1.105:48860", "192.168.1.125:48860", "mac.local:48860"},
	}
	unix, err := unixJoinScript(session, "0.0.24", "", "")
	if err != nil {
		t.Fatal(err)
	}
	win, err := windowsJoinScript(session, "0.0.24", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(unix, `"$1" version`) || !strings.Contains(unix, `"$1" --version`) {
		t.Fatalf("unix script must probe uv with --version:\n%s", unix)
	}
	if strings.Contains(win, `& $Path version`) || !strings.Contains(win, `& $Path --version`) {
		t.Fatalf("windows script must probe uv with --version:\n%s", win)
	}
	if strings.Contains(win, "Select-Object") {
		t.Fatalf("windows script must not pipe native uv commands into Select-Object before reading $LASTEXITCODE:\n%s", win)
	}
	if strings.Contains(win, "exit ") || !strings.Contains(win, "if ($LASTEXITCODE -ne 0) { return }") {
		t.Fatalf("windows iex script must use return instead of exit so interactive PowerShell stays open:\n%s", win)
	}
	if strings.Contains(unix, "for HUB in") || strings.Contains(win, "foreach ($Hub in $Hubs) {\n  &") ||
		strings.Contains(unix, "Unable to reach an InferYard Hub address") ||
		strings.Contains(win, "Unable to reach an InferYard Hub address") {
		t.Fatalf("join scripts must pass all candidate hubs to one join invocation:\nunix:\n%s\nwin:\n%s", unix, win)
	}
	if !strings.Contains(unix, "tool dir --bin") || !strings.Contains(win, "tool dir --bin") {
		t.Fatalf("join scripts must prefer persistent uv tool binary:\nunix:\n%s\nwin:\n%s", unix, win)
	}
	for _, addr := range session.CandidateAddrs {
		if !strings.Contains(unix, "--hub '"+addr+"'") || !strings.Contains(win, "'"+addr+"'") {
			t.Fatalf("candidate hub %q missing from join scripts", addr)
		}
	}
}
