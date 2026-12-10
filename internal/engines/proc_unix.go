//go:build !windows

package engines

import (
	"os"
	"os/exec"
	"syscall"
)

func applyNoWindow(_ *exec.Cmd) {}

func isLinked(p string) (bool, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	return info.Mode()&os.ModeSymlink != 0, nil
}

func statVersionCacheMeta(p string) (dev, ino uint64, size, mtimeNS int64, ok bool) {
	info, err := os.Stat(p)
	if err != nil {
		return 0, 0, 0, 0, false
	}
	st, valid := info.Sys().(*syscall.Stat_t)
	if !valid || st.Ino == 0 {
		return 0, 0, 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), info.Size(), info.ModTime().UnixNano(), true
}
