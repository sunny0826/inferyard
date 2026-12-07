package mcp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// EndpointEnvVar overrides the default mcp-endpoint.json discovery path.
	EndpointEnvVar = "INFERYARD_STUDIO_MCP_ENDPOINT"
	// EndpointFileName is the discovery record written beside Studio settings.json.
	EndpointFileName = "mcp-endpoint.json"
)

// EndpointRecord describes the local loopback MCP server hosted by a running Studio instance.
type EndpointRecord struct {
	Version   string `json:"version"`
	PID       int    `json:"pid"`
	URL       string `json:"url"`
	Token     string `json:"token"`
	ConfigDir string `json:"config_dir"`
	StartedAt string `json:"started_at"`
}

// DefaultEndpointPath resolves the discovery file path using the same OS config directory as core.New.
func DefaultEndpointPath() (string, error) {
	if envPath := strings.TrimSpace(os.Getenv(EndpointEnvVar)); envPath != "" {
		return filepath.Clean(envPath), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "InferYard Studio", EndpointFileName), nil
}

// ResolveEndpointPath returns explicit path, then INFERYARD_STUDIO_MCP_ENDPOINT, then the OS default.
func ResolveEndpointPath(explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return filepath.Clean(trimmed), nil
	}
	return DefaultEndpointPath()
}

// EndpointPathForConfigDir returns the discovery path inside a Studio config directory (or env override).
func EndpointPathForConfigDir(configDir string) string {
	if envPath := strings.TrimSpace(os.Getenv(EndpointEnvVar)); envPath != "" {
		return filepath.Clean(envPath)
	}
	return filepath.Join(configDir, EndpointFileName)
}

func generateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// WriteEndpointRecord atomically persists the discovery file with 0600 permissions without following symlinks.
func WriteEndpointRecord(path string, rec EndpointRecord) error {
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write MCP endpoint through symlink: %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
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
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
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

// ReadEndpointRecord reads and validates an endpoint discovery record without following symlinks.
func ReadEndpointRecord(path string) (EndpointRecord, error) {
	var rec EndpointRecord
	st, err := os.Lstat(path)
	if err != nil {
		return rec, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return rec, fmt.Errorf("refusing to read MCP endpoint symlink: %s", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, fmt.Errorf("invalid MCP endpoint file: %w", err)
	}
	if strings.TrimSpace(rec.URL) == "" || strings.TrimSpace(rec.Token) == "" {
		return rec, errors.New("incomplete MCP endpoint record")
	}
	if err := validateEndpointURL(rec.URL); err != nil {
		return rec, err
	}
	return rec, nil
}

func validateEndpointURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Host == "" {
		return errors.New("MCP endpoint URL must use http on loopback")
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return nil
	default:
		return fmt.Errorf("refusing non-loopback MCP endpoint host: %s", parsed.Hostname())
	}
}

// RemoveEndpointIfOwned deletes path only if it still matches this process's PID and token.
func RemoveEndpointIfOwned(path string, pid int, token string) error {
	rec, err := ReadEndpointRecord(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return nil
	}
	if rec.PID != pid || rec.Token != token {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
