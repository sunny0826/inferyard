//go:build darwin || linux

package localnode

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const unixMaxSunPath = 104

// InstanceLock holds an exclusive non-blocking flock on node.lock for the daemon lifetime.
type InstanceLock struct {
	file *os.File
	path string
}

// AcquireInstanceLock ensures dir exists with 0700 permissions and acquires a non-blocking
// exclusive flock on <dir>/node.lock BEFORE any socket unlink, DB open, or service adoption.
func AcquireInstanceLock(dir string) (*InstanceLock, error) {
	if err := ensurePrivateDir(dir); err != nil {
		return nil, err
	}
	return AcquireExclusiveLock(filepath.Join(dir, DefaultLockName))
}

// AcquireExclusiveLock acquires a non-blocking exclusive flock on lockPath with 0600 mode.
func AcquireExclusiveLock(lockPath string) (*InstanceLock, error) {
	fd, err := syscall.Open(lockPath, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open instance lock: %w", err)
	}
	file := os.NewFile(uintptr(fd), lockPath)
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("chmod instance lock: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("flock instance lock: %w", err)
	}
	return &InstanceLock{file: file, path: lockPath}, nil
}

// Close releases the instance lock and closes its descriptor without unlinking the lock file.
func (l *InstanceLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}

// ProbeFileLock non-blockingly checks whether an external process holds an exclusive flock on path.
// Returns (false, nil) if path does not exist or lock is currently unheld.
func ProbeFileLock(path string) (bool, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return false, nil
		}
		return false, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("lock path is not a regular file")
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return true, nil
		}
		return false, err
	}
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	return false, nil
}

// ValidateSocketPath checks Unix sun_path byte-length bounds before socket creation.
func ValidateSocketPath(sockPath string) error {
	if sockPath == "" {
		return fmt.Errorf("socket path is required")
	}
	if len(sockPath) >= unixMaxSunPath {
		return fmt.Errorf("%w: unix socket path is %d bytes (limit < %d): %s", ErrSocketPathTooLong, len(sockPath), unixMaxSunPath, sockPath)
	}
	return nil
}

// ListenTransport binds a 0600 Unix domain socket without mutating unrelated parent dirs.
// Callers MUST hold InstanceLock before calling ListenTransport so stale sockets are only
// unlinked by the single elected daemon owner.
func ListenTransport(sockPath string) (net.Listener, string, error) {
	return listenTransport("", sockPath)
}

func listenTransport(stateDir, sockPath string) (net.Listener, string, error) {
	if err := ValidateSocketPath(sockPath); err != nil {
		return nil, "", err
	}
	if err := ensureSocketDir(stateDir, filepath.Dir(sockPath)); err != nil {
		return nil, "", err
	}
	if err := removeStaleSocket(stateDir, sockPath); err != nil {
		return nil, "", err
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, "", fmt.Errorf("listen unix socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, "", fmt.Errorf("chmod unix socket: %w", err)
	}
	return ln, sockPath, nil
}

func removeStaleSocket(stateDir, sockPath string) error {
	info, err := os.Lstat(sockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat socket path: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refusing to unlink non-socket path: %s", sockPath)
	}
	if !isPathInsideDir(sockPath, stateDir) {
		if err := probeLiveSocket(sockPath); err != nil {
			return err
		}
	}
	if err := os.Remove(sockPath); err != nil {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	return nil
}

func probeLiveSocket(sockPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	conn, err := DialTransport(ctx, sockPath)
	cancel()
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("%w: live listener already bound at %s", ErrAlreadyRunning, sockPath)
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return fmt.Errorf("refusing to unlink inaccessible socket %s: %w", sockPath, err)
	}
	return nil
}

// DialTransport connects to a daemon Unix domain socket.
func DialTransport(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}

func openNoFollowReadOnly(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func ensureSocketDir(stateDir, sockDir string) error {
	if sameDir(sockDir, stateDir) {
		return ensurePrivateDir(sockDir)
	}
	info, err := os.Lstat(sockDir)
	if os.IsNotExist(err) {
		return mkdirPrivate(sockDir)
	}
	if err != nil {
		return fmt.Errorf("lstat %s: %w", sockDir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		targetInfo, statErr := os.Stat(sockDir)
		if statErr != nil || !targetInfo.IsDir() {
			return fmt.Errorf("unsafe socket dir: %s", sockDir)
		}
		return nil
	}
	if !info.IsDir() {
		return fmt.Errorf("socket parent is not a directory: %s", sockDir)
	}
	return nil
}

func mkdirPrivate(dir string) error {
	return ensurePrivateDir(dir)
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("lstat %s: %w", dir, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe daemon dir: %s", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod %s: %w", dir, err)
	}
	return nil
}
