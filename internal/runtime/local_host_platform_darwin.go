//go:build darwin

package runtime

import (
	"context"
	"strings"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func backendGPUPlatform(ctx context.Context, system, backend string) (map[string]any, error) {
	if backend == "metal" {
		if system != "Darwin" || platforms.ArchitectureName() != "arm64" {
			return nil, &evidence.PreflightError{Code: "metal_device_unavailable"}
		}
		gpu := platforms.AppleGPUSnapshot(ctx, true)
		if asString(gpu["status"]) != "observed" {
			return nil, &evidence.PreflightError{Code: "metal_device_unavailable"}
		}
		matched := false
		for _, row := range asMapSlice(gpu["devices"]) {
			if asBool(row["metal_supported"]) && strings.HasPrefix(asString(row["name"]), "Apple") {
				matched = true
				break
			}
		}
		if !matched {
			return nil, &evidence.PreflightError{Code: "metal_device_unavailable"}
		}
		mergedGPU, _ := deepCopyAny(gpu).(map[string]any)
		mergedGPU["backend"] = "metal"
		return map[string]any{
			"apple_silicon": true,
			"apple_gpu":     gpu,
			"gpu":           mergedGPU,
		}, nil
	}
	return nil, nil
}

func hasMappedInodePlatform(pid int, device uint32, inode uint64) (bool, error) {
	return platforms.HasMappedInode(pid, device, inode)
}
