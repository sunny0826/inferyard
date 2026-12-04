package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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

func TestDiscoveryScryptMACVectorMatchesPython(t *testing.T) {
	const (
		code      = "839204"
		nonce     = "0123456789abcdef0123456789abcdef"
		wantProbe = "7b2c584702bf9ef5754785c2cdd215600c0375c9549b1c55b7f8ef5bf42e2556"
		wantOffer = "783ee45a6c5d15203db64f0528ffab40b3459d0b625af6ea3efd825d96e69ea0"
	)
	ca := strings.Repeat("aa", 32)
	if got := discoveryProbeMAC(code, nonce); got != wantProbe {
		t.Fatalf("discoveryProbeMAC = %q, want %q", got, wantProbe)
	}
	if got := discoveryOfferMAC(code, nonce, ca, []string{"192.168.1.10:48860"}); got != wantOffer {
		t.Fatalf("discoveryOfferMAC = %q, want %q", got, wantOffer)
	}
}

func TestPairingSessionLocksOutAfterRepeatedInvalidAttempts(t *testing.T) {
	h := startTestHub(t)
	session, err := h.hub.StartPairingSession(context.Background(), PairingSessionOptions{TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(session.CLICommand, "--ca-sha256 "+session.CASha256) {
		t.Fatalf("explicit --hub CLICommand must pin --ca-sha256, got %q", session.CLICommand)
	}
	handler := h.hub.joinHTTPHandler()
	// Non-code probes such as /favicon.ico must not lock out a valid pairing session.
	for range maxPairingFailures + 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("favicon status = %d", rec.Code)
		}
	}
	if _, ok := h.hub.ActivePairingSession(); !ok {
		t.Fatal("malformed HTTP path unexpectedly invalidated pairing session")
	}

	wrongCode := "000000"
	if session.Code == wrongCode {
		wrongCode = "000001"
	}
	// Repeated broadcasts of the same failed (nonce, MAC) probe from one user typo
	// must deduplicate to a single attempt instead of immediately locking out the session.
	const dupNonce = "0123456789abcdef0123456789abcdef"
	dupMAC := strings.Repeat("0", 64)
	for range maxPairingFailures + 5 {
		if _, ok := h.hub.verifyAndBuildDiscoveryOffer(dupNonce, dupMAC); ok {
			t.Fatal("forged discovery MAC unexpectedly succeeded")
		}
	}
	if _, ok := h.hub.ActivePairingSession(); !ok {
		t.Fatal("retransmitted identical failed probe unexpectedly locked out pairing session")
	}

	// Mix invalid attempts across HTTP code lookup, distinct discovery probe, and TLS code validation.
	for i := range maxPairingFailures - 3 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+wrongCode, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("wrong code attempt %d status = %d", i, rec.Code)
		}
	}
	if _, ok := h.hub.verifyAndBuildDiscoveryOffer("fedcba9876543210fedcba9876543210", dupMAC); ok {
		t.Fatal("forged discovery MAC unexpectedly succeeded")
	}
	if _, ok := h.hub.validPairingCode(wrongCode); ok {
		t.Fatal("wrong TLS pairing code unexpectedly succeeded")
	}
	// The 10th failed attempt must invalidate the active pairing session completely.
	if _, ok := h.hub.ActivePairingSession(); ok {
		t.Fatal("pairing session stayed active after exceeding maxPairingFailures")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+session.Code, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("locked-out session still served join script: status=%d", rec.Code)
	}
}

func TestPairingApprovalAfterHandshakeDeadlineSucceeds(t *testing.T) {
	h := startTestHub(t)
	h.hub.handshakeTTL = 30 * time.Millisecond
	_, _, reader, request := h.beginPairingWithTTL(t, 5*time.Second)
	// Approve after the initial handshake deadline has elapsed, still well within the pairing TTL.
	time.Sleep(60 * time.Millisecond)
	credentials, err := h.hub.DecidePairing(PairingDecision{
		RequestID: request.RequestID, Option: PairingApprove,
	})
	if err != nil {
		t.Fatalf("DecidePairing after handshake deadline: %v", err)
	}
	response := decodePairingResponse(t, reader)
	if !response.OK || response.NodeID != credentials.NodeID {
		t.Fatalf("slow approval response = %+v, want OK for %s", response, credentials.NodeID)
	}
}
