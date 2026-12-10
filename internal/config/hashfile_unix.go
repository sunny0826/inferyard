//go:build !windows

package config

import (
	"os"
	"syscall"
)

func fileDevIno(_ *os.File, info os.FileInfo) (uint64, uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), true
}

func pathDevIno(_ string, info os.FileInfo) (uint64, uint64, bool) {
	return fileDevIno(nil, info)
}
