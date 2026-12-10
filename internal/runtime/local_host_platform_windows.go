//go:build windows

package runtime

import (
	"context"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func backendGPUPlatform(ctx context.Context, _ string, backend string) (map[string]any, error) {
	switch backend {
	case "cuda":
		gpu := platforms.NVIDIASnapshot(ctx)
		if asString(gpu["status"]) != "observed" {
			return nil, &evidence.PreflightError{Code: "cuda_device_unavailable"}
		}
		return map[string]any{
			"gpu": map[string]any{
				"backend": "cuda",
				"source":  "nvidia-smi",
				"devices": gpu["devices"],
			},
		}, nil
	case "hip":
		gpu := platforms.AMDWindowsSnapshot(ctx, true)
		if asString(gpu["status"]) != "observed" {
			return nil, &evidence.PreflightError{Code: "hip_device_unavailable"}
		}
		src := asString(gpu["source"])
		if src == "" {
			src = "rocm"
		}
		return map[string]any{
			"gpu": map[string]any{
				"backend": "hip",
				"source":  src,
				"devices": gpu["devices"],
			},
		}, nil
	default:
		return nil, nil
	}
}

func hasMappedInodePlatform(int, uint32, uint64) (bool, error) { return false, nil }
