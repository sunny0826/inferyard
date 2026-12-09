package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	windowsSIDTimeout = 10 * time.Second
	windowsACLTimeout = 15 * time.Second
)

var secretCredentialNames = []string{
	caCertFileName,
	clientCertFileName,
	clientKeyFileName,
	configFileName,
}

// PairingResponse represents the Hub's NDJSON reply to a pairing request.
type PairingResponse struct {
	OK              bool     `json:"ok"`
	Decision        string   `json:"decision,omitempty"`
	Error           string   `json:"error,omitempty"`
	Message         string   `json:"message,omitempty"`
	NodeID          string   `json:"node_id"`
	DisplayName     string   `json:"display_name,omitempty"`
	CACertPEM       string   `json:"ca_cert_pem"`
	ClientCertPEM   string   `json:"client_cert_pem"`
	ClientKeyPEM    string   `json:"client_key_pem"`
	HubAddrs        []string `json:"hub_addrs"`
	CertSerial      string   `json:"cert_serial,omitempty"`
	CertFingerprint string   `json:"cert_fingerprint,omitempty"`
}

// CommandRunner executes an external command and returns its stdout output.
type CommandRunner func(ctx context.Context, argv []string) ([]byte, error)

type savePairingConfig struct {
	runner CommandRunner
	sid    string
	goos   string
}

// SavePairingOption customizes SavePairing behavior (for testing ACL handling).
type SavePairingOption func(*savePairingConfig)

// WithACLRunner overrides the subprocess runner used for Windows ACL restriction.
func WithACLRunner(runner CommandRunner) SavePairingOption {
	return func(c *savePairingConfig) { c.runner = runner }
}

// WithACLSID supplies an explicit Windows user SID instead of querying whoami.
func WithACLSID(sid string) SavePairingOption {
	return func(c *savePairingConfig) { c.sid = sid }
}

// WithACLGOOS overrides the target OS for ACL restriction checks in tests.
func WithACLGOOS(goos string) SavePairingOption {
	return func(c *savePairingConfig) { c.goos = goos }
}

func resolveWindowsSystemTool(name string) string {
	if runtime.GOOS != "windows" {
		return name
	}
	return resolveWindowsSystemToolForRoot(name, os.Getenv("SystemRoot"), os.Stat)
}

func resolveWindowsSystemToolForRoot(
	name, systemRoot string,
	stat func(string) (os.FileInfo, error),
) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower != "whoami" && lower != "icacls" {
		return name
	}
	root := strings.TrimSpace(systemRoot)
	if root == "" {
		root = `C:\Windows`
	}
	candidate := filepath.Join(root, "System32", lower+".exe")
	if stat != nil {
		if info, err := stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return name
}

func defaultCommandRunner(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty command")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, resolveWindowsSystemTool(argv[0]), argv[1:]...)
	return cmd.Output()
}

// WindowsACLCommand builds the icacls command granting exclusive full control to sid.
func WindowsACLCommand(path, sid string, isDir bool) ([]string, error) {
	if sid == "" || !strings.HasPrefix(sid, "S-") || strings.ContainsAny(sid, "\r\n\x00") {
		return nil, errors.New("invalid Windows user SID")
	}
	if path == "" || strings.ContainsAny(path, "\r\n\x00") {
		return nil, errors.New("invalid Windows ACL target path")
	}
	grant := "*" + sid + ":F"
	if isDir {
		grant = "*" + sid + ":(OI)(CI)F"
	}
	return []string{"icacls", path, "/inheritance:r", "/grant:r", grant}, nil
}

// ParseWindowsSIDOutput extracts the user SID from `whoami /user /fo csv /nh` output.
func ParseWindowsSIDOutput(raw string) (string, error) {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parts := strings.Split(trimmed, ",")
		if len(parts) < 2 {
			return "", errors.New("Windows user SID unavailable")
		}
		sid := strings.Trim(strings.TrimSpace(parts[1]), `"`)
		if !strings.HasPrefix(sid, "S-") || strings.ContainsAny(sid, "\r\n\x00") {
			return "", errors.New("Windows user SID unavailable")
		}
		return sid, nil
	}
	return "", errors.New("Windows user SID unavailable")
}

// CurrentWindowsSID queries the current user's SID via whoami.
func CurrentWindowsSID(ctx context.Context, runner CommandRunner) (string, error) {
	if runner == nil {
		runner = defaultCommandRunner
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qCtx, cancel := context.WithTimeout(ctx, windowsSIDTimeout)
	defer cancel()
	out, err := runner(qCtx, []string{"whoami", "/user", "/fo", "csv", "/nh"})
	if err != nil {
		return "", fmt.Errorf("query Windows user SID: %w", err)
	}
	return ParseWindowsSIDOutput(string(out))
}

func effectiveACLRunner(cfg savePairingConfig) CommandRunner {
	if cfg.runner != nil {
		return cfg.runner
	}
	return defaultCommandRunner
}

func resolveWindowsACLSID(ctx context.Context, runner CommandRunner, cfg *savePairingConfig) (string, error) {
	if cfg.sid != "" {
		return cfg.sid, nil
	}
	resolved, err := CurrentWindowsSID(ctx, runner)
	if err != nil {
		return "", err
	}
	cfg.sid = resolved
	return resolved, nil
}

func restrictWindowsDirACL(ctx context.Context, root string, cfg *savePairingConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runner := effectiveACLRunner(*cfg)
	sid, err := resolveWindowsACLSID(ctx, runner, cfg)
	if err != nil {
		return err
	}
	return runWindowsACL(ctx, runner, root, sid, true)
}

func restrictWindowsFileACLs(ctx context.Context, files []string, cfg savePairingConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runner := effectiveACLRunner(cfg)
	sid, err := resolveWindowsACLSID(ctx, runner, &cfg)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := runWindowsACL(ctx, runner, file, sid, false); err != nil {
			return err
		}
	}
	return nil
}

func runWindowsACL(ctx context.Context, runner CommandRunner, path, sid string, isDir bool) error {
	argv, err := WindowsACLCommand(path, sid, isDir)
	if err != nil {
		return err
	}
	cmdCtx, cancel := context.WithTimeout(ctx, windowsACLTimeout)
	defer cancel()
	if _, err := runner(cmdCtx, argv); err != nil {
		return fmt.Errorf("restrict ACL for %s: %w", filepath.Base(path), err)
	}
	return nil
}

func validatePairingResponse(resp PairingResponse, caSHA256 string) (string, []string, error) {
	if strings.TrimSpace(resp.NodeID) == "" ||
		resp.CACertPEM == "" ||
		resp.ClientCertPEM == "" ||
		resp.ClientKeyPEM == "" {
		return "", nil, errors.New("approved pairing response is missing credentials")
	}
	pinned, err := NormalizeFingerprint(caSHA256)
	if err != nil {
		return "", nil, err
	}
	if err := verifyCAPEMPin([]byte(resp.CACertPEM), pinned); err != nil {
		return "", nil, errors.New("returned CA certificate does not match pinned SPKI")
	}
	hubs, err := normalizeHubAddrs(resp.HubAddrs)
	if err != nil {
		return "", nil, errors.New("approved pairing response is missing hub_addrs")
	}
	return pinned, hubs, nil
}

func secureStateDir(stateDir string) (string, error) {
	root, err := ResolveStateDir(stateDir)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(root); err == nil {
		if isLinkOrReparse(info) || !info.IsDir() {
			return "", errors.New("node state directory must be a real directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	} else if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if isLinkOrReparse(info) || !info.IsDir() {
		return "", errors.New("node state directory must be a real directory")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(root, 0o700); err != nil {
			return "", err
		}
	}
	return root, nil
}

func writeAtomicPrivateBytes(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpName, perm); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func checkNoExistingCredentials(root string) ([]string, error) {
	paths := make([]string, 0, len(secretCredentialNames))
	for _, name := range secretCredentialNames {
		p := filepath.Join(root, name)
		paths = append(paths, p)
		_, err := os.Lstat(p)
		if err == nil {
			return nil, fmt.Errorf("node credentials already exist (%s): %w", name, os.ErrExist)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return paths, nil
}

func buildPairedAgentConfig(resp PairingResponse, pinned string, hubs []string, autostartMode string) AgentConfig {
	cfg := AgentConfig{
		SchemaVersion:      1,
		NodeID:             strings.TrimSpace(resp.NodeID),
		DisplayName:        resp.DisplayName,
		HubAddrs:           hubs,
		CASha256:           pinned,
		CAFile:             caCertFileName,
		ClientCertFile:     clientCertFileName,
		ClientKeyFile:      clientKeyFileName,
		AutostartMode:      autostartMode,
		AllowedTunnelPorts: []int{},
	}
	if uvPath := strings.TrimSpace(os.Getenv("INFERYARD_UV")); filepath.IsAbs(uvPath) {
		cfg.UVPath = uvPath
	}
	return cfg
}

// SavePairing validates and atomically writes the 4 node credential files with
// restricted permissions/ACLs, refusing to overwrite existing credentials and
// rolling back on any write or ACL failure.
func SavePairing(
	stateDir string,
	resp PairingResponse,
	caSHA256, autostartMode string,
	opts ...SavePairingOption,
) (AgentConfig, error) {
	var cfgOpts savePairingConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfgOpts)
		}
	}
	pinned, hubs, err := validatePairingResponse(resp, caSHA256)
	if err != nil {
		return AgentConfig{}, err
	}
	root, err := secureStateDir(stateDir)
	if err != nil {
		return AgentConfig{}, err
	}
	paths, err := checkNoExistingCredentials(root)
	if err != nil {
		return AgentConfig{}, err
	}
	agentCfg := buildPairedAgentConfig(resp, pinned, hubs, autostartMode)
	if err := writeAndRestrictCredentials(root, paths, resp, agentCfg, cfgOpts); err != nil {
		rollbackFiles(paths)
		return AgentConfig{}, err
	}
	return agentCfg, nil
}

func writeAndRestrictCredentials(
	root string,
	paths []string,
	resp PairingResponse,
	agentCfg AgentConfig,
	cfgOpts savePairingConfig,
) error {
	cfgJSON, err := json.MarshalIndent(agentCfg, "", "  ")
	if err != nil {
		return err
	}
	cfgJSON = append(cfgJSON, '\n')
	ctx := context.Background()
	if err := applyDirACL(ctx, root, &cfgOpts); err != nil {
		return err
	}
	contents := [][]byte{
		[]byte(resp.CACertPEM),
		[]byte(resp.ClientCertPEM),
		[]byte(resp.ClientKeyPEM),
		cfgJSON,
	}
	for i, path := range paths {
		if err := writeAtomicPrivateBytes(path, contents[i], 0o600); err != nil {
			return err
		}
	}
	return applyFileACLs(ctx, paths, cfgOpts)
}

func applyDirACL(ctx context.Context, root string, cfg *savePairingConfig) error {
	if cfg.goos == "windows" {
		return restrictWindowsDirACL(ctx, root, cfg)
	}
	if cfg.goos != "" {
		return nil
	}
	return restrictPlatformDirACL(ctx, root, cfg)
}

func applyFileACLs(ctx context.Context, files []string, cfg savePairingConfig) error {
	if cfg.goos == "windows" {
		return restrictWindowsFileACLs(ctx, files, cfg)
	}
	if cfg.goos != "" {
		return nil
	}
	return restrictPlatformFileACLs(ctx, files, cfg)
}

func rollbackFiles(paths []string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

// RemoveCredentials removes the 4 node credential files from stateDir, refusing
// to operate on a symlinked state directory or symlinked credential files.
func RemoveCredentials(stateDir string) error {
	root, err := ResolveStateDir(stateDir)
	if err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if isLinkOrReparse(info) || !info.IsDir() {
		return errors.New("node state directory must be a real directory")
	}
	for _, name := range secretCredentialNames {
		p := filepath.Join(root, name)
		fi, statErr := os.Lstat(p)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return statErr
		}
		if isLinkOrReparse(fi) {
			return errors.New("refusing to remove symlinked node credentials")
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
