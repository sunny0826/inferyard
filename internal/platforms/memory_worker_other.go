//go:build !darwin && !windows

package platforms

import "io"

func memPlatformSupported() bool { return false }

func memPlatformIsWindows() bool { return false }

func memRunPlatformWorker(w io.Writer, _ int) int {
	_ = memEmitLine(w, "error", nil)
	return 2
}

func memFallbackHost(_ int, rowCount int) map[string]any {
	return map[string]any{
		"memory_total":     memReading(nil, memMacOSMemTotalSource, "deadline"),
		"memory_available": memReading(nil, memMacOSMemAvailSource, "deadline"),
		"total_pids":       rowCount,
	}
}
