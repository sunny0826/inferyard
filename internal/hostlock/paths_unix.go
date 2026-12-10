//go:build !windows

package hostlock

import "path/filepath"

const unixDefaultDir = "/var/tmp"

// ResolveDefaultDir returns the fixed host-wide lock directory on Unix systems.
func ResolveDefaultDir() (string, error) {
	return unixDefaultDir, nil
}

// ResolveDefaultLockPath returns the fixed host-wide lock file path on Unix systems.
func ResolveDefaultLockPath() (string, error) {
	return filepath.Join(unixDefaultDir, LockFileName), nil
}

// ResolveDefaultStatePath returns the fixed host-wide state file path on Unix systems.
func ResolveDefaultStatePath() (string, error) {
	return filepath.Join(unixDefaultDir, StateFileName), nil
}

// DefaultDir returns the fixed host-wide lock directory (/var/tmp on Unix).
func DefaultDir() string {
	return unixDefaultDir
}

// DefaultLockPath returns the fixed host-wide lock path (/var/tmp/inferyard-host.lock on Unix).
func DefaultLockPath() string {
	return filepath.Join(unixDefaultDir, LockFileName)
}

// DefaultStatePath returns the fixed host-wide state path (/var/tmp/inferyard-host.state.json on Unix).
func DefaultStatePath() string {
	return filepath.Join(unixDefaultDir, StateFileName)
}
