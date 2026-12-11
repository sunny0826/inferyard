//go:build unix

package extensions

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func monotonicNS() int64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err == nil {
		ns := ts.Sec*1_000_000_000 + ts.Nsec
		if ns > 0 {
			return ns
		}
	}
	return fallbackMonotonicNS()
}

func processCPUNS() int64 {
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &ru); err == nil {
		u := int64(ru.Utime.Sec)*1_000_000_000 + int64(ru.Utime.Usec)*1_000
		s := int64(ru.Stime.Sec)*1_000_000_000 + int64(ru.Stime.Usec)*1_000
		if total := u + s; total >= 0 {
			return total
		}
	}
	return 0
}

func gracefulTerminate(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	return proc.Signal(syscall.SIGTERM)
}

func openExclusiveNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
}

func syncDir(dir string) error {
	df, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := df.Sync()
	closeErr := df.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
