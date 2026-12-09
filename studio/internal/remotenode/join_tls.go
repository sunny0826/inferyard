package remotenode

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"

	"inferyard/studio/internal/remote"
)

func containsSpace(s string) bool {
	return strings.IndexFunc(s, unicode.IsSpace) >= 0
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ParseHubAddr validates and splits a Hub endpoint in host:port or [IPv6]:port form.
func ParseHubAddr(raw string) (string, int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "://") || containsSpace(trimmed) {
		return "", 0, errors.New("hub must be host:port")
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil || host == "" {
		return "", 0, errors.New("hub must be host:port")
	}
	if !isAllASCIIDigits(portStr) {
		return "", 0, errors.New("hub port must be an integer")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, errors.New("invalid hub address")
	}
	return host, port, nil
}

// NormalizeHubAddrsInput splits comma-separated Hub inputs, validates each host:port,
// and deduplicates preserving order.
func NormalizeHubAddrsInput(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			host, port, err := ParseHubAddr(part)
			if err != nil {
				return nil, err
			}
			out = append(out, net.JoinHostPort(host, strconv.Itoa(port)))
		}
	}
	out = dedupeStrings(out)
	if len(out) == 0 {
		return nil, errors.New("at least one hub address is required")
	}
	return out, nil
}

// BuildPairingTLSConfig creates a TLS 1.3 client config that verifies the peer chain
// in a single handshake against the exact SPKI-pinned CA certificate and serverHost SAN.
func BuildPairingTLSConfig(serverHost, expectedCASHA256 string) (*tls.Config, error) {
	pinned, err := NormalizeFingerprint(expectedCASHA256)
	if err != nil {
		return nil, err
	}
	dnsName := strings.Trim(strings.TrimSpace(serverHost), "[]")
	if dnsName == "" {
		return nil, errors.New("server host is required")
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		MaxVersion:         tls.VersionTLS13,
		ServerName:         dnsName,
		InsecureSkipVerify: true, // Strictly verified against pinned SPKI root and DNSName below.
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyPinnedPairingChain(rawCerts, dnsName, pinned)
		},
	}, nil
}

func verifyPinnedPairingChain(rawCerts [][]byte, serverHost, pinnedHex string) error {
	if len(rawCerts) == 0 {
		return errors.New("server presented no certificates")
	}
	certs := make([]*x509.Certificate, 0, len(rawCerts))
	pinnedIdx := -1
	for i, raw := range rawCerts {
		parsed, err := x509.ParseCertificate(raw)
		if err != nil {
			return fmt.Errorf("parse server certificate: %w", err)
		}
		certs = append(certs, parsed)
		digest := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
		actual := hex.EncodeToString(digest[:])
		if pinnedIdx < 0 && subtle.ConstantTimeCompare([]byte(actual), []byte(pinnedHex)) == 1 {
			pinnedIdx = i
		}
	}
	if pinnedIdx < 0 {
		return errors.New("pinned CA SPKI fingerprint does not match peer certificate chain")
	}
	roots := x509.NewCertPool()
	roots.AddCert(certs[pinnedIdx])
	intermediates := x509.NewCertPool()
	for i, cert := range certs {
		if i != 0 && i != pinnedIdx {
			intermediates.AddCert(cert)
		}
	}
	_, err := certs[0].Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		DNSName:       serverHost,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return fmt.Errorf("verify server certificate against pinned CA: %w", err)
	}
	return nil
}

func writePairHello(conn *tls.Conn, hello pairHelloPayload, timeout time.Duration) error {
	payload, err := json.Marshal(hello)
	if err != nil {
		return err
	}
	if len(payload)+1 > remote.MaxControlLineBytes {
		return errors.New("pairing hello exceeds maximum control frame size")
	}
	frame := append([]byte(remote.HandshakePairPrefix+"\n"), payload...)
	frame = append(frame, '\n')
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	if _, err := conn.Write(frame); err != nil {
		return err
	}
	return conn.SetWriteDeadline(time.Time{})
}

func readPairingResponse(conn *tls.Conn, timeout time.Duration) (PairingResponse, error) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_response_invalid", Message: err.Error(), Err: err}
	}
	reader := bufio.NewReaderSize(conn, 16*1024)
	line, err := readBoundedNDJSONLine(reader, remote.MaxControlLineBytes)
	if err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_response_invalid", Message: err.Error(), Err: err}
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return PairingResponse{}, &PairingError{Reason: "pairing_response_invalid"}
	}
	var resp PairingResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return PairingResponse{}, &PairingError{Reason: "pairing_response_invalid", Message: err.Error(), Err: err}
	}
	return resp, nil
}

func readBoundedNDJSONLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		frag, err := reader.ReadSlice('\n')
		line = append(line, frag...)
		if len(line) > limit {
			return nil, errors.New("pairing response exceeds maximum size")
		}
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}
