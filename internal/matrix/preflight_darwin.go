//go:build darwin

package matrix

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"inferyard/internal/platforms"
)

func defaultAvailableRAM(_ context.Context) int64 {
	if avail, ok := platforms.VMAvailableBytes(); ok && avail >= 0 {
		return avail
	}
	return 0
}

func defaultProcessNames(ctx context.Context) map[string]struct{} {
	if ctx == nil {
		ctx = context.Background()
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(qCtx, "ps", "-A", "-o", "comm=").Output()
	names := make(map[string]struct{})
	if err != nil {
		return names
	}
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		base := normalizeProcessName(filepath.Base(trimmed))
		if base != "" {
			names[base] = struct{}{}
		}
	}
	return names
}
