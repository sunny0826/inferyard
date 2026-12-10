//go:build linux

package runtime

import (
	"bufio"
	"context"
	"os"
	"strconv"
	"strings"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

type linuxTempSensors struct {
	inner *platforms.LinuxSensors
}

func newDefaultTempSensors(sysRoot string) (SafetySensorSource, bool) {
	return &linuxTempSensors{inner: platforms.NewLinuxSensors(sysRoot, 256)}, false
}

func (s *linuxTempSensors) Metadata() map[string]any {
	if s == nil || s.inner == nil {
		return map[string]any{"sources": []map[string]any{}}
	}
	return filterTemperatureMetadata(s.inner.Metadata())
}

func (s *linuxTempSensors) Collect(phase string, key any) []map[string]any {
	if s == nil || s.inner == nil {
		return []map[string]any{}
	}
	return filterTemperatureRows(s.inner.Collect(phase, key))
}

func (s *linuxTempSensors) Close() {}

func defaultMemAvailableBytes(_ context.Context) (int64, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, &evidence.PreflightError{Code: "system_memory_unavailable"}
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			break
		}
		kb, pErr := strconv.ParseInt(fields[1], 10, 64)
		if pErr != nil || kb < 0 {
			break
		}
		return kb * 1024, nil
	}
	return 0, &evidence.PreflightError{Code: "system_memory_unavailable"}
}
