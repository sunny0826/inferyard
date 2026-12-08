//go:build windows

package localnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	winLockfileFailImmediately = 0x00000001
	winLockfileExclusiveLock   = 0x00000002
	winErrLockViolation        = syscall.Errno(33)
	windowsMaxSunPath          = 108
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockEx       = kernel32DLL.NewProc("LockFileEx")
	procUnlkEx       = kernel32DLL.NewProc("UnlockFileEx")
	procCreateMutexW = kernel32DLL.NewProc("CreateMutexW")
)

// InstanceLock holds an exclusive non-blocking LockFileEx lock on node.lock paired with
// a cross-session Global\InferYardNodeOwner-<sid-hash> mutex when permitted by Windows.
type InstanceLock struct {
	file  *os.File
	mutex syscall.Handle
	path  string
}

// WindowsOwnerMutexName formats the cross-session per-SID kernel mutex name.
// Incorporating the cleaned state directory ensures parallel test directories do not
// collide while all sessions (console, RDP, SSH, service) targeting the same user state
// directory serialize on the exact same Global\ mutex.
func WindowsOwnerMutexName(userSID, stateDir string) string {
	seed := strings.TrimSpace(userSID)
	if cleanDir := strings.TrimSpace(stateDir); cleanDir != "" {
		if abs, err := filepath.Abs(cleanDir); err == nil {
			cleanDir = abs
		}
		seed += "\x00" + strings.ToLower(filepath.Clean(cleanDir))
	}
	sum := sha256.Sum256([]byte(seed))
	return `Global\InferYardNodeOwner-` + hex.EncodeToString(sum[:16])
}

// AcquireInstanceLock ensures dir exists, acquires LockFileEx on <dir>\node.lock, and
// creates the cross-session Global\InferYardNodeOwner-<sid-hash> mutex (gracefully falling
// back to the held SID-scoped LockFileEx if Global\ creation returns ERROR_ACCESS_DENIED).
func AcquireInstanceLock(dir string) (*InstanceLock, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", dir, err)
	}
	lock, err := AcquireExclusiveLock(filepath.Join(dir, DefaultLockName))
	if err != nil {
		return nil, err
	}
	handle, err := acquireCrossSessionMutex(dir)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	lock.mutex = handle
	return lock, nil
}

func acquireCrossSessionMutex(stateDir string) (syscall.Handle, error) {
	sid, err := currentUserSID()
	if err != nil {
		return 0, fmt.Errorf("resolve current user SID: %w", err)
	}
	namePtr, err := syscall.UTF16PtrFromString(WindowsOwnerMutexName(sid, stateDir))
	if err != nil {
		return 0, err
	}
	r1, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if r1 == 0 {
		if errors.Is(callErr, syscall.ERROR_ACCESS_DENIED) {
			return 0, nil
		}
		return 0, fmt.Errorf("create cross-session mutex: %w", callErr)
	}
	handle := syscall.Handle(r1)
	if errors.Is(callErr, syscall.ERROR_ALREADY_EXISTS) {
		_ = syscall.CloseHandle(handle)
		return 0, ErrAlreadyRunning
	}
	return handle, nil
}

func currentUserSID() (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String()
}

// AcquireExclusiveLock acquires a non-blocking exclusive LockFileEx lock on lockPath.
func AcquireExclusiveLock(lockPath string) (*InstanceLock, error) {
	file, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open instance lock: %w", err)
	}
	if err := tryLockWindowsFile(file); err != nil {
		_ = file.Close()
		if errors.Is(err, winErrLockViolation) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("lock instance file: %w", err)
	}
	return &InstanceLock{file: file, path: lockPath}, nil
}

// Close releases the cross-session mutex and LockFileEx lock and closes their handles.
func (l *InstanceLock) Close() error {
	if l == nil {
		return nil
	}
	if l.mutex != 0 {
		_ = syscall.CloseHandle(l.mutex)
		l.mutex = 0
	}
	if l.file == nil {
		return nil
	}
	var ov syscall.Overlapped
	_, _, _ = procUnlkEx.Call(l.file.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
	err := l.file.Close()
	l.file = nil
	return err
}

// ProbeFileLock non-blockingly checks whether an external process holds an exclusive lock on path.
func ProbeFileLock(path string) (bool, error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = file.Close() }()

	if err := tryLockWindowsFile(file); err != nil {
		if errors.Is(err, winErrLockViolation) {
			return true, nil
		}
		return false, err
	}
	var ov syscall.Overlapped
	_, _, _ = procUnlkEx.Call(file.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
	return false, nil
}

// ValidateSocketPath checks Windows AF_UNIX sun_path byte-length bounds before socket creation.
func ValidateSocketPath(sockPath string) error {
	if sockPath == "" {
		return fmt.Errorf("socket path is required")
	}
	if len(sockPath) >= windowsMaxSunPath {
		return fmt.Errorf("%w: AF_UNIX socket path is %d bytes (limit < %d): %s", ErrSocketPathTooLong, len(sockPath), windowsMaxSunPath, sockPath)
	}
	return nil
}

// ListenTransport binds an AF_UNIX socket on Windows 10+ (supported natively under CGO_ENABLED=0).
func ListenTransport(sockPath string) (net.Listener, string, error) {
	return listenTransport("", sockPath)
}

func listenTransport(stateDir, sockPath string) (net.Listener, string, error) {
	if err := ValidateSocketPath(sockPath); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, "", fmt.Errorf("mkdir %s: %w", filepath.Dir(sockPath), err)
	}
	if err := removeStaleSocket(stateDir, sockPath); err != nil {
		return nil, "", err
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, "", fmt.Errorf("listen unix socket: %w", err)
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
	if info.IsDir() || info.Mode().IsRegular() || info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refusing to unlink non-socket path: %s", sockPath)
	}
	if !isPathInsideDir(sockPath, stateDir) {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		conn, dialErr := DialTransport(ctx, sockPath)
		cancel()
		if dialErr == nil {
			_ = conn.Close()
			return fmt.Errorf("%w: live listener already bound at %s", ErrAlreadyRunning, sockPath)
		}
	}
	if err := os.Remove(sockPath); err != nil {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	return nil
}

// DialTransport connects to a daemon AF_UNIX socket on Windows.
func DialTransport(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}

func openNoFollowReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}

func tryLockWindowsFile(file *os.File) error {
	var ov syscall.Overlapped
	flags := uintptr(winLockfileExclusiveLock | winLockfileFailImmediately)
	r1, _, err := procLockEx.Call(file.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
	if r1 == 0 {
		return err
	}
	return nil
}
