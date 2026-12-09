//go:build windows

package remotenode

import (
	"os"
	"syscall"
)

const fileAttributeReparsePoint = 0x0400

func isLinkOrReparse(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if winData, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return winData.FileAttributes&fileAttributeReparsePoint != 0
	}
	return false
}
