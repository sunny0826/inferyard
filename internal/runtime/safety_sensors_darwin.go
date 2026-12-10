//go:build darwin

package runtime

import (
	"context"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

type darwinTempSensors struct {
	inner *platforms.MacOSSensors
}

func newDefaultTempSensors(_ string) (SafetySensorSource, bool) {
	return &darwinTempSensors{inner: platforms.NewMacOSSensors()}, true
}

func (s *darwinTempSensors) Metadata() map[string]any {
	if s == nil || s.inner == nil {
		return map[string]any{"sources": []map[string]any{}}
	}
	return filterTemperatureMetadata(s.inner.Metadata())
}

func (s *darwinTempSensors) Collect(phase string, key any) []map[string]any {
	if s == nil || s.inner == nil {
		return []map[string]any{}
	}
	return filterTemperatureRows(s.inner.Collect(phase, key))
}

func (s *darwinTempSensors) Close() {
	if s != nil && s.inner != nil {
		s.inner.Close()
	}
}

func defaultMemAvailableBytes(_ context.Context) (int64, error) {
	avail, ok := platforms.VMAvailableBytes()
	if !ok || avail < 0 {
		return 0, &evidence.PreflightError{Code: "system_memory_unavailable"}
	}
	return avail, nil
}
