//go:build !windows

package inferyard

import (
	"os/exec"
	"syscall"
)

type processHandle struct{}

func prepareProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func interruptProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	}
}

func killProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
func attachProcess(*exec.Cmd) *processHandle { return &processHandle{} }
func (*processHandle) kill(cmd *exec.Cmd)  { killProcess(cmd) }
func (*processHandle) close()              {}
