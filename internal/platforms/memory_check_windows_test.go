//go:build windows

package platforms

import (
	"os"
	"os/signal"
	"testing"

	"golang.org/x/sys/windows"
)

func memTestIgnoreAllTermSignals() {
	signal.Ignore(os.Interrupt)
}

func memTestAssertProcessDead(t *testing.T, pid int) {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err == nil && code == 259 {
		t.Fatalf("expected child pid %d to be dead, but STILL_ACTIVE", pid)
	}
}
