//go:build windows

package hostlock

import (
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const csidlCommonAppData = 0x0023

var (
	shell32DLL          = windows.NewLazySystemDLL("shell32.dll")
	procSHGetFolderPath = shell32DLL.NewProc("SHGetFolderPathW")
)

// ResolveDefaultDir returns the system-wide Windows common application data directory
// via SHGetFolderPathW(CSIDL_COMMON_APPDATA), independent of %ProgramData%.
func ResolveDefaultDir() (string, error) {
	var buf [windows.MAX_PATH]uint16
	r, _, _ := procSHGetFolderPath.Call(
		0,
		uintptr(csidlCommonAppData),
		0,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if r != 0 {
		return "", newError(ErrCodeCommonDataUnavailable, "SHGetFolderPathW(CSIDL_COMMON_APPDATA) failed", nil)
	}
	dir := syscall.UTF16ToString(buf[:])
	if dir == "" {
		return "", newError(ErrCodeCommonDataUnavailable, "SHGetFolderPathW returned empty path", nil)
	}
	return filepath.Clean(dir), nil
}

// ResolveDefaultLockPath returns the system-wide Windows host lock path.
func ResolveDefaultLockPath() (string, error) {
	dir, err := ResolveDefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, LockFileName), nil
}

// ResolveDefaultStatePath returns the system-wide Windows host state path.
func ResolveDefaultStatePath() (string, error) {
	dir, err := ResolveDefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, StateFileName), nil
}

// DefaultDir returns the fixed Windows common application data directory, or "" if unavailable.
func DefaultDir() string {
	dir, err := ResolveDefaultDir()
	if err != nil {
		return ""
	}
	return dir
}

// DefaultLockPath returns the fixed Windows host lock file path, or "" if unavailable.
func DefaultLockPath() string {
	dir := DefaultDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, LockFileName)
}

// DefaultStatePath returns the fixed Windows host state file path, or "" if unavailable.
func DefaultStatePath() string {
	dir := DefaultDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, StateFileName)
}
