//go:build darwin

package preparation

import (
	"context"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"

	"inferyard/internal/platforms"
)

func hasAppleMetal(gpu map[string]any) bool {
	if gpu == nil {
		return false
	}
	var devs []map[string]any
	switch x := gpu["devices"].(type) {
	case []map[string]any:
		devs = x
	case []any:
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				devs = append(devs, m)
			}
		}
	}
	for _, d := range devs {
		if supported, ok := d["metal_supported"].(bool); ok && supported {
			if name, _ := d["name"].(string); strings.HasPrefix(name, "Apple") {
				return true
			}
		}
	}
	return false
}

func darwinArm64Capable() (bool, bool) {
	if runtime.GOARCH == "arm64" {
		return true, true
	}
	v, err := unix.SysctlUint32("hw.optional.arm64")
	if err != nil {
		return false, false
	}
	if v == 1 {
		return true, true
	}
	if v == 0 {
		return false, true
	}
	return false, false
}

func darwinConfirmedNoMetalHost(ctx context.Context) bool {
	arm64, known := darwinArm64Capable()
	if !known {
		return false
	}
	if !arm64 {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gpu := platforms.AppleGPUSnapshot(ctx, true)
	if strVal(gpu["status"]) == "observed" {
		return !hasAppleMetal(gpu)
	}
	return strVal(gpu["reason"]) == "no_accelerator_devices"
}

func amdSnapshotHost(_ context.Context, _ string) map[string]any {
	return map[string]any{"status": "unavailable", "reason": "unsupported_platform"}
}
