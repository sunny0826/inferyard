package localnode

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	hostLockFileName  = "inferyard-host.lock"
	hostStateFileName = "inferyard-host.state.json"
)

// DefaultStateDir resolves the default per-user state directory for inferyardd.
func DefaultStateDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("INFERYARD_NODE_STATE_DIR")); env != "" {
		return filepath.Clean(env), nil
	}
	if runtime.GOOS == "windows" {
		if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
			return filepath.Join(base, "InferYard", "node"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".inferyard", "node"), nil
}

// DefaultHostLockDir resolves the platform default directory holding inferyard-host.lock
// and inferyard-host.state.json, matching cli/src/inferyard/runtime/lock.py.
func DefaultHostLockDir() string {
	if runtime.GOOS == "windows" {
		if base := strings.TrimSpace(os.Getenv("ProgramData")); base != "" {
			return filepath.Clean(base)
		}
		return filepath.Clean(`C:\ProgramData`)
	}
	return "/var/tmp"
}

// ResolveSocketPath resolves a socket path from stateDir and an optional socket argument.
// When socket is empty, DefaultSocketName inside stateDir is used. When socket is a bare
// filename (no path separator), it is joined under stateDir.
func ResolveSocketPath(stateDir, socket string) string {
	trimmed := strings.TrimSpace(socket)
	if trimmed == "" {
		if stateDir == "" {
			return ""
		}
		return filepath.Join(stateDir, DefaultSocketName)
	}
	if filepath.IsAbs(trimmed) || strings.ContainsRune(trimmed, filepath.Separator) || strings.ContainsRune(trimmed, '/') {
		return filepath.Clean(trimmed)
	}
	if stateDir == "" {
		return filepath.Clean(trimmed)
	}
	return filepath.Join(stateDir, trimmed)
}

// ResolveHostLockPaths resolves the host measurement lock and state file paths from Config.
func ResolveHostLockPaths(hostLockDir, hostLockPath, hostStatePath string) (string, string) {
	lockPath := strings.TrimSpace(hostLockPath)
	statePath := strings.TrimSpace(hostStatePath)
	dir := strings.TrimSpace(hostLockDir)
	if dir != "" {
		if lockPath == "" {
			lockPath = filepath.Join(dir, hostLockFileName)
		}
		if statePath == "" {
			statePath = filepath.Join(dir, hostStateFileName)
		}
	}
	return lockPath, statePath
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func canonicalExistingDir(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func sameDir(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	if infoA, errA := os.Stat(a); errA == nil {
		if infoB, errB := os.Stat(b); errB == nil {
			return os.SameFile(infoA, infoB)
		}
	}
	return canonicalExistingDir(a) == canonicalExistingDir(b)
}

func isPathInsideDir(path, dir string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(dir) == "" {
		return false
	}
	base := canonicalExistingDir(dir)
	targetDir := canonicalExistingDir(filepath.Dir(path))
	rel, err := filepath.Rel(base, targetDir)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
