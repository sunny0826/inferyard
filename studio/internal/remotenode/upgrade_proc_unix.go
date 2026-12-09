//go:build !windows

package remotenode

import (
	"os/exec"
	"syscall"
)

func configureDetachedUpgradeCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
