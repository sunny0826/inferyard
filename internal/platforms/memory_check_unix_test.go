//go:build !windows

package platforms

import (
	"errors"
	"os"
	"os/signal"
	"syscall"
	"testing"
)

func memTestIgnoreAllTermSignals() {
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
}

func memTestAssertProcessDead(t *testing.T, pid int) {
	t.Helper()
	err := syscall.Kill(pid, 0)
	if !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("expected child pid %d to be dead/reaped (ESRCH), got err=%v", pid, err)
	}
}
