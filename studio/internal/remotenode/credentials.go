// Package remotenode implements the Go remote node agent speaking InferYard
// Control v2 and Tunnel v1 over TLS 1.3 mTLS.
package remotenode

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// StateDirEnvVar is the environment variable overriding the default node state directory.
	StateDirEnvVar = "INFERYARD_NODE_STATE_DIR"

	configFileName     = "agent_config.json"
	caCertFileName     = "ca.pem"
	clientCertFileName = "client.pem"
	clientKeyFileName  = "client.key"
)

// AgentConfig matches the Python-compatible agent_config.json schema written during pairing.
type AgentConfig struct {
	SchemaVersion      int      `json:"schema_version"`
	NodeID             string   `json:"node_id"`
	DisplayName        string   `json:"display_name,omitempty"`
	HubAddrs           []string `json:"hub_addrs"`
	CASha256           string   `json:"ca_sha256"`
	CAFile             string   `json:"ca_file,omitempty"`
	ClientCertFile     string   `json:"client_cert_file,omitempty"`
	ClientKeyFile      string   `json:"client_key_file,omitempty"`
	AutostartMode      string   `json:"autostart_mode,omitempty"`
	AllowedTunnelPorts []int    `json:"allowed_tunnel_ports,omitempty"`
	UVPath             string   `json:"uv_path,omitempty"`
	PythonExecutable   string   `json:"python_executable,omitempty"`
}

// Credentials bundles the resolved node state directory, parsed agent config,
// and TLS 1.3 mTLS configuration for dialing the Hub.
type Credentials struct {
	StateDir  string
	Config    AgentConfig
	TLSConfig *tls.Config
	CAPEM     []byte
}

// DefaultStateDir returns INFERYARD_NODE_STATE_DIR if set, otherwise ~/.inferyard/node,
// matching cli/src/inferyard/node/credentials.py.
func DefaultStateDir() (string, error) {
	if configured := strings.TrimSpace(os.Getenv(StateDirEnvVar)); configured != "" {
		return expandUserPath(configured)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return expandUserPath(filepath.Join(home, ".inferyard", "node"))
}

// ResolveStateDir resolves an explicit --state-dir flag, falling back to DefaultStateDir.
func ResolveStateDir(explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return expandUserPath(trimmed)
	}
	return DefaultStateDir()
}

func expandUserPath(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home dir: %w", err)
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve absolute state dir: %w", err)
	}
	return filepath.Clean(abs), nil
}

// LoadCredentials reads Python-compatible node credentials from stateDir and builds
// a TLS 1.3 mTLS client config that strictly verifies the Hub server certificate
// against ca.pem without requiring static IP/hostname SAN matches.
func LoadCredentials(stateDir string) (*Credentials, error) {
	resolved, err := ResolveStateDir(stateDir)
	if err != nil {
		return nil, err
	}
	if err := requireRealDir(resolved); err != nil {
		return nil, err
	}
	cfg, err := loadAgentConfig(filepath.Join(resolved, configFileName))
	if err != nil {
		return nil, err
	}
	caPEM, err := readRegularNoSymlink(filepath.Join(resolved, caCertFileName))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", caCertFileName, err)
	}
	if cfg.CASha256 != "" {
		if err := verifyCAPEMPin(caPEM, cfg.CASha256); err != nil {
			return nil, err
		}
	}
	certPEM, err := readRegularNoSymlink(filepath.Join(resolved, clientCertFileName))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", clientCertFileName, err)
	}
	keyPEM, err := readRegularNoSymlink(filepath.Join(resolved, clientKeyFileName))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", clientKeyFileName, err)
	}
	tlsCfg, err := BuildClientTLSConfig(caPEM, certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &Credentials{
		StateDir:  resolved,
		Config:    cfg,
		TLSConfig: tlsCfg,
		CAPEM:     caPEM,
	}, nil
}

func loadAgentConfig(path string) (AgentConfig, error) {
	raw, err := readRegularNoSymlink(path)
	if err != nil {
		return AgentConfig{}, fmt.Errorf("read %s: %w", configFileName, err)
	}
	var cfg AgentConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return AgentConfig{}, fmt.Errorf("decode %s: %w", configFileName, err)
	}
	if cfg.SchemaVersion != 1 || strings.TrimSpace(cfg.NodeID) == "" {
		return AgentConfig{}, errors.New("invalid node agent config")
	}
	hubs, err := normalizeHubAddrs(cfg.HubAddrs)
	if err != nil {
		return AgentConfig{}, err
	}
	cfg.HubAddrs = hubs
	cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	cfg.CASha256 = strings.TrimSpace(cfg.CASha256)
	cfg.UVPath = strings.TrimSpace(cfg.UVPath)
	cfg.PythonExecutable = strings.TrimSpace(cfg.PythonExecutable)
	return cfg, nil
}

func normalizeHubAddrs(addrs []string) ([]string, error) {
	if len(addrs) == 0 {
		return nil, errors.New("node agent config has no hub addresses")
	}
	seen := make(map[string]struct{}, len(addrs))
	out := make([]string, 0, len(addrs))
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		if err := validateHostPort(addr); err != nil {
			return nil, err
		}
		if _, dup := seen[addr]; !dup {
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("node agent config has no valid hub addresses")
	}
	return out, nil
}

func validateHostPort(addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || strings.TrimSpace(host) == "" {
		return fmt.Errorf("invalid hub address %q", addr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid hub port in %q", addr)
	}
	return nil
}

// BuildClientTLSConfig builds a TLS 1.3 client config that presents the node's
// client certificate and strictly verifies the Hub's certificate chain against
// caPEM without hostname matching (matching cli/src/inferyard/node/tls.py).
func BuildClientTLSConfig(caPEM, clientCertPEM, clientKeyPEM []byte) (*tls.Config, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("invalid CA certificate PEM")
	}
	clientCert, err := tls.X509KeyPair(clientCertPEM, clientKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("load client certificate keypair: %w", err)
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{clientCert},
		InsecureSkipVerify: true, // Hostname check disabled for dynamic LAN/Tailscale IPs; strict CA verification below.
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyServerCertificates(rawCerts, roots)
		},
	}, nil
}

func verifyServerCertificates(rawCerts [][]byte, roots *x509.CertPool) error {
	if len(rawCerts) == 0 {
		return errors.New("server presented no certificates")
	}
	certs := make([]*x509.Certificate, 0, len(rawCerts))
	for _, raw := range rawCerts {
		parsed, err := x509.ParseCertificate(raw)
		if err != nil {
			return fmt.Errorf("parse server certificate: %w", err)
		}
		certs = append(certs, parsed)
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	_, err := certs[0].Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return fmt.Errorf("verify server certificate against node CA: %w", err)
	}
	return nil
}

func verifyCAPEMPin(caPEM []byte, expectedHex string) error {
	normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expectedHex), ":", ""))
	if len(normalized) != 64 {
		return errors.New("invalid ca_sha256 fingerprint")
	}
	if _, err := hex.DecodeString(normalized); err != nil {
		return errors.New("invalid ca_sha256 fingerprint")
	}
	rest := caPEM
	for len(rest) > 0 {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = next
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		digest := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
		actual := hex.EncodeToString(digest[:])
		if subtle.ConstantTimeCompare([]byte(actual), []byte(normalized)) == 1 {
			return nil
		}
	}
	return errors.New("ca.pem does not match ca_sha256 SPKI pin")
}

func requireRealDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat node state dir: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("node state directory must be a real directory")
	}
	return nil
}

func readRegularNoSymlink(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular non-symlink file", filepath.Base(path))
	}
	return os.ReadFile(path)
}
