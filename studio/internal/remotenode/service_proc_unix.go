//go:build !windows

package remotenode

import (
	"os/exec"
	"syscall"
)

func configureDetachedServiceCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
