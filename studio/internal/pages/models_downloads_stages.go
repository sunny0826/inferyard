package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/l10n"
)

func downloadStageDot(c *ui.Context, key, stage string, progress float64, size float32) {
	t := tokens(c)
	switch stage {
	case "verifying", "verifying_installation":
		dotProgressMorph(c, key, dots.PatternScan, 0, size, t.Color.Active.Solid, "")
	default:
		dotProgressRing(c, key, progress, size, t.Color.Active.Solid, "")
	}
}

func downloadStageLabel(stage string) string {
	switch stage {
	case "downloading":
		return l10n.TR("downloads.stage.downloading")
	case "verifying":
		return l10n.TR("downloads.stage.verifying")
	case "extracting":
		return l10n.TR("downloads.stage.extracting")
	case "preparing":
		return l10n.TR("downloads.stage.preparing")
	case "preflight":
		return l10n.TR("downloads.stage.preflight")
	case "downloading_runtime":
		return l10n.TR("downloads.stage.downloading_runtime")
	case "setup_engine":
		return l10n.TR("downloads.stage.setup_engine")
	case "upgrading":
		return l10n.TR("downloads.stage.upgrading")
	case "downloading_model":
		return l10n.TR("downloads.stage.downloading_model")
	case "verifying_installation":
		return l10n.TR("downloads.stage.verifying_installation")
	case "preparing_uv":
		return l10n.TR("downloads.stage.preparing_uv")
	case "creating_venv":
		return l10n.TR("downloads.stage.creating_venv")
	case "installing_packages":
		return l10n.TR("downloads.stage.installing_packages")
	case "registering_engine":
		return l10n.TR("downloads.stage.registering_engine")
	}
	return ""
}

func engineTaskStatus(task core.DownloadTask) string {
	if task.Kind == "engine_update" {
		switch task.State {
		case "downloading":
			return l10n.TR("downloads.engine_update.downloading")
		case "done":
			return l10n.TR("downloads.engine_update.done")
		case "failed":
			return l10n.TR("downloads.engine_update.failed")
		case "cancelled":
			return l10n.TR("downloads.engine_update.cancelled")
		}
		return l10n.TR("downloads.engine_update.unknown")
	}
	switch task.State {
	case "downloading":
		return l10n.TR("downloads.engine_archive.downloading")
	case "done":
		return l10n.TR("downloads.engine_archive.done")
	case "failed":
		return l10n.TR("downloads.engine_archive.failed")
	case "cancelled":
		return l10n.TR("downloads.engine_archive.cancelled")
	}
	return l10n.TR("downloads.engine_archive.unknown")
}

func downloadStateKind(state string) stateKind {
	switch state {
	case "done":
		return stateSuccess
	case "failed":
		return stateDanger
	case "downloading":
		return stateActive
	}
	return stateNeutral
}

func downloadTaskMetaLine(c *ui.Context, task core.DownloadTask, indeterminate bool) string {
	if indeterminate {
		return engineTaskStatus(task)
	}
	var parts []string
	if task.TotalBytes != nil {
		total := *task.TotalBytes
		pct := max(0.0, progressValue(task.DownloadedBytes, task.TotalBytes)*100)
		parts = append(parts, fmt.Sprintf("%s / %s (%.1f%%)", formatDownloadBytes(task.DownloadedBytes), formatDownloadBytes(total), pct))
		if task.BytesPerSecond != nil && *task.BytesPerSecond > 0 {
			parts = append(parts, formatRate(*task.BytesPerSecond))
			if task.State == "downloading" && task.DownloadedBytes < total && (task.Stage == "" || task.Stage == "downloading") {
				eta := formatDownloadETA(float64(total-task.DownloadedBytes) / (*task.BytesPerSecond))
				parts = append(parts, trf(c, "downloads.eta.remaining", "eta", eta))
			}
		} else if st := downloadStageLabel(task.Stage); task.State == "downloading" && st != "" && task.Stage != "downloading" {
			parts = append(parts, st)
		}
		return joinParts(parts)
	}
	parts = append(parts, formatDownloadBytes(task.DownloadedBytes))
	if task.BytesPerSecond != nil && *task.BytesPerSecond > 0 {
		parts = append(parts, formatRate(*task.BytesPerSecond))
	}
	if st := downloadStageLabel(task.Stage); st != "" {
		parts = append(parts, st)
	}
	return joinParts(parts)
}
