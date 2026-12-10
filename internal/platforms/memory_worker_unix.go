//go:build !windows

package platforms

import (
	"os"
	"os/exec"
	"syscall"
)

func memConfigureWorkerCmd(_ *exec.Cmd) {}

func memGracefulTerminate(proc *os.Process) error {
	return proc.Signal(syscall.SIGTERM)
}
