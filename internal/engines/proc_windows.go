//go:build windows

package engines

import (
	"os"
	"os/exec"
	"syscall"
)

const (
	createNoWindow            = 0x08000000
	fileAttributeReparsePoint = 0x0400
)

func applyNoWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

func isLinked(p string) (bool, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	if attr, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return attr.FileAttributes&fileAttributeReparsePoint != 0, nil
	}
	return false, nil
}

func statVersionCacheMeta(_ string) (uint64, uint64, int64, int64, bool) {
	return 0, 0, 0, 0, false
}
