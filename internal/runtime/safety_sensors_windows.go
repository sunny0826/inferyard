//go:build !darwin && !linux

package runtime

import (
	"context"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

type noopTempSensors struct{}

func newDefaultTempSensors(_ string) (SafetySensorSource, bool) {
	return &noopTempSensors{}, false
}

func (*noopTempSensors) Metadata() map[string]any {
	return map[string]any{
		"sources":          []map[string]any{},
		"discovery_issues": []map[string]any{},
		"missing_metrics":  []string{"temperature"},
	}
}

func (*noopTempSensors) Collect(string, any) []map[string]any { return []map[string]any{} }
func (*noopTempSensors) Close()                               {}

func defaultMemAvailableBytes(ctx context.Context) (int64, error) {
	snap, err := platforms.EnvironmentSnapshot(ctx, nil)
	if err != nil {
		return 0, &evidence.PreflightError{Code: "system_memory_unavailable"}
	}
	avail, ok := strictInt64(snap["mem_available_bytes"])
	if !ok || avail < 0 {
		return 0, &evidence.PreflightError{Code: "system_memory_unavailable"}
	}
	return avail, nil
}
