//go:build !windows

package matrix

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// OutputLock represents an exclusive OS lock held on <out>/.matrix.lock.
type OutputLock struct {
	file *os.File
}

// AcquireOutputLock takes an exclusive OS lock on <outDir>/.matrix.lock, waiting up to wait
// to tolerate momentary status probes.
func AcquireOutputLock(outDir string, wait time.Duration) (*OutputLock, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(outDir, OutputLockFile)
	fd, err := unix.Open(lockPath, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), lockPath)
	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return &OutputLock{file: file}, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			_ = file.Close()
			return nil, err
		}
		if !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, &MatrixBlockedError{Reason: "matrix_already_running"}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Release unlocks and closes the output lock descriptor.
func (l *OutputLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	unlockErr := unix.Flock(int(f.Fd()), unix.LOCK_UN)
	closeErr := f.Close()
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
