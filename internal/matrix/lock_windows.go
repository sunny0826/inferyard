//go:build windows

package matrix

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// OutputLock represents an exclusive OS lock held on <out>/.matrix.lock.
type OutputLock struct {
	handle windows.Handle
}

// AcquireOutputLock takes an exclusive OS lock on <outDir>/.matrix.lock, waiting up to wait
// to tolerate momentary status probes.
func AcquireOutputLock(outDir string, wait time.Duration) (*OutputLock, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(outDir, OutputLockFile)
	ptr, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}
	const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		shareAll,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	deadline := time.Now().Add(wait)
	for {
		var ov windows.Overlapped
		err := windows.LockFileEx(h, flags, 0, 1, 0, &ov)
		if err == nil {
			return &OutputLock{handle: h}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			_ = windows.CloseHandle(h)
			return nil, err
		}
		if !time.Now().Before(deadline) {
			_ = windows.CloseHandle(h)
			return nil, &MatrixBlockedError{Reason: "matrix_already_running"}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Release unlocks and closes the output lock handle.
func (l *OutputLock) Release() error {
	if l == nil || l.handle == windows.InvalidHandle || l.handle == 0 {
		return nil
	}
	h := l.handle
	l.handle = windows.InvalidHandle
	var ov windows.Overlapped
	unlockErr := windows.UnlockFileEx(h, 0, 1, 0, &ov)
	closeErr := windows.CloseHandle(h)
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

// OutputRunning reports whether a live `matrix run` holds <outDir>/.matrix.lock.
// Probing never creates outDir.
func OutputRunning(outDir string) bool {
	lockPath := filepath.Join(outDir, OutputLockFile)
	info, err := os.Stat(lockPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	lock, err := AcquireOutputLock(outDir, 0)
	if err != nil {
		_, blocked := IsBlocked(err)
		return blocked
	}
	_ = lock.Release()
	return false
}
