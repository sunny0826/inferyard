//go:build windows

package remotenode

import (
	"os/exec"
	"syscall"
)

const (
	winCreateNewProcessGroup = 0x00000200
	winCreateNoWindow        = 0x08000000
)

func configureDetachedServiceCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNewProcessGroup | winCreateNoWindow,
	}
}
