//go:build !windows

package core

import (
	"math"
	"os"
	"strings"
	"syscall"
)

type fileInodeKey struct {
	dev uint64
	ino uint64
}

func DiskFreeBytesForPath(path string) *int64 {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	resolved, err := canonical(path)
	if err != nil {
		return nil
	}
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return nil
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(resolved, &stat); err != nil || stat.Bsize <= 0 {
		return nil
	}
	bsize, bavail := uint64(stat.Bsize), uint64(stat.Bavail)
	if bavail > math.MaxInt64/bsize {
		return nil
	}
	return ptr(int64(bavail * bsize))
}

func fileInodeLinks(_ string, info os.FileInfo) (fileInodeKey, uint64, bool) {
	if info == nil {
		return fileInodeKey{}, 1, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil || st.Nlink == 0 {
		return fileInodeKey{}, 1, false
	}
	return fileInodeKey{dev: uint64(st.Dev), ino: uint64(st.Ino)}, uint64(st.Nlink), true
}
