//go:build !windows

package platforms

import (
	"os"
	"os/exec"
	"syscall"
)

func applyNoWindow(_ *exec.Cmd) {}

func statDeviceID(path string) (uint64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true
}

func durabilityMeta() map[string]any {
	return map[string]any{
		"file_contents":        "fsync",
		"snapshot_publication": "link_or_replace",
		"directory_fsync":      true,
	}
}
