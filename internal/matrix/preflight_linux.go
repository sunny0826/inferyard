//go:build linux

package matrix

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func defaultAvailableRAM(_ context.Context) int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	var avail, free, buffers, cached int64
	hasAvail := false
	for _, line := range strings.Split(string(raw), "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		valKiB, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || valKiB < 0 {
			continue
		}
		valBytes := valKiB * 1024
		switch strings.TrimSpace(key) {
		case "MemAvailable":
			avail = valBytes
			hasAvail = true
		case "MemFree":
			free = valBytes
		case "Buffers":
			buffers = valBytes
		case "Cached":
			cached = valBytes
		}
	}
	if hasAvail {
		return avail
	}
	return free + buffers + cached
}

func defaultProcessNames(_ context.Context) map[string]struct{} {
	names := make(map[string]struct{})
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidStr := entry.Name()
		if _, err := strconv.Atoi(pidStr); err != nil {
			continue
		}
		commRaw, err := os.ReadFile(filepath.Join("/proc", pidStr, "comm"))
		if err != nil {
			continue
		}
		comm := strings.TrimSpace(string(commRaw))
		if norm := normalizeProcessName(comm); norm != "" {
			names[norm] = struct{}{}
		}
		// Linux /proc/<pid>/comm truncates process names at 15 bytes; also inspect cmdline[0]
		// so longer names (e.g. polystrata-server) match psutil.Process.name().
		if len(comm) >= 15 {
			if cmdRaw, cErr := os.ReadFile(filepath.Join("/proc", pidStr, "cmdline")); cErr == nil && len(cmdRaw) > 0 {
				arg0 := cmdRaw
				if idx := bytes.IndexByte(cmdRaw, 0); idx >= 0 {
					arg0 = cmdRaw[:idx]
				}
				if base := normalizeProcessName(filepath.Base(string(arg0))); base != "" {
					names[base] = struct{}{}
				}
			}
		}
	}
	return names
}
