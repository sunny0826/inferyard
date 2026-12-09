//go:build windows

package remotenode

import (
	"os/exec"
	"syscall"
)

const winDetachedProcess = 0x00000008

func configureDetachedUpgradeCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNewProcessGroup | winDetachedProcess,
	}
}
