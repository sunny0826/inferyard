package desktop

import (
	"path/filepath"
	"strings"

	"inferyard/studio/internal/core"
)

// ProjectTrayDownloads summarizes active local downloads with 5%-quantized progress.
func ProjectTrayDownloads(tasks []core.DownloadTask, onOpenLibrary func()) TrayDownloadSummary {
	summary := TrayDownloadSummary{ProgressPct: -1}
	var totalBytes, doneBytes int64
	hasBytes := false
	var singlePct *float64
	for _, task := range tasks {
		if !isActiveTrayDownloadState(task.State) {
			continue
		}
		summary.ActiveCount++
		if summary.ActiveCount == 1 {
			summary.PrimaryName = trayDownloadName(task)
			singlePct = task.Percent
		} else {
			summary.PrimaryName = ""
			singlePct = nil
		}
		if task.TotalBytes != nil && *task.TotalBytes > 0 {
			hasBytes = true
			totalBytes += *task.TotalBytes
			if task.DownloadedBytes > 0 {
				doneBytes += min(task.DownloadedBytes, *task.TotalBytes)
			}
		}
	}
	if summary.ActiveCount == 0 {
		return summary
	}
	summary.OnOpenLibrary = onOpenLibrary
	if hasBytes && totalBytes > 0 {
		rawPct := int(min(max(doneBytes, 0), totalBytes) * 100 / totalBytes)
		summary.ProgressPct = QuantizeTrayProgress(rawPct)
	} else if summary.ActiveCount == 1 && singlePct != nil {
		summary.ProgressPct = QuantizeTrayProgress(int(*singlePct))
	}
	return summary
}

// QuantizeTrayProgress rounds a percentage into 5% steps while preserving 0 and 100.
func QuantizeTrayProgress(pct int) int {
	if pct < 0 {
		return -1
	}
	if pct >= 100 {
		return 100
	}
	return (pct / 5) * 5
}

func isActiveTrayDownloadState(state string) bool {
	switch strings.TrimSpace(state) {
	case "downloading", "queued", "preparing":
		return true
	default:
		return false
	}
}

func trayDownloadName(task core.DownloadTask) string {
	for _, candidate := range []string{task.DisplayName, task.OutName} {
		if v := strings.TrimSpace(candidate); v != "" {
			return v
		}
	}
	if task.FileName != nil {
		if v := strings.TrimSuffix(strings.TrimSpace(*task.FileName), ".part"); v != "" {
			return v
		}
	}
	if outDir := strings.TrimSpace(task.OutDir); outDir != "" {
		return filepath.Base(outDir)
	}
	return ""
}

// ProjectTrayBenchmarks summarizes active local benchmark and context-speed tasks.
func ProjectTrayBenchmarks(tasks []core.RunTask, onOpenBenchmarks func()) TrayBenchmarkSummary {
	var summary TrayBenchmarkSummary
	for _, task := range tasks {
		if isTerminalTrayRunState(task.State) {
			continue
		}
		if task.Queued || task.State == "queued" {
			summary.QueuedCount++
		} else {
			summary.RunningCount++
		}
	}
	if summary.ActiveCount() > 0 {
		summary.OnOpenBenchmarks = onOpenBenchmarks
	}
	return summary
}

func isTerminalTrayRunState(state string) bool {
	return state == "" || state == "done" || state == "failed" || state == "cancelled"
}

func projectTrayState(state string) TrayEngineState {
	switch state {
	case "starting":
		return TrayEngineStarting
	case "running":
		return TrayEngineRunning
	case "stopping":
		return TrayEngineStopping
	case "failed":
		return TrayEngineFailed
	case "orphaned":
		return TrayEngineOrphaned
	default:
		return TrayEngineIdle
	}
}

func trayStatePriority(state TrayEngineState) int {
	switch state {
	case TrayEngineOrphaned:
		return 6
	case TrayEngineFailed:
		return 5
	case TrayEngineStarting:
		return 4
	case TrayEngineStopping:
		return 3
	case TrayEngineRunning:
		return 2
	default:
		return 1
	}
}
