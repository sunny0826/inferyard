package pages

import (
	"cmp"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) downloadDisplayPriority(task core.DownloadTask, index int) int {
	switch task.State {
	case "downloading":
		return 0
	case "failed":
		if !s.downloadResolved(task, index) {
			return 1
		}
	}
	return 2
}

func (s *viewState) orderedDownloads() []core.DownloadTask {
	type rankedTask struct {
		task     core.DownloadTask
		priority int
	}
	ranked := make([]rankedTask, 0, len(s.downloads))
	for i, task := range s.downloads {
		if s.isDownloadDismissed(task) {
			continue
		}
		ranked = append(ranked, rankedTask{task: task, priority: s.downloadDisplayPriority(task, i)})
	}
	slices.SortStableFunc(ranked, func(a, b rankedTask) int {
		if a.priority != b.priority {
			return cmp.Compare(a.priority, b.priority)
		}
		aEngine := a.task.Kind == "engine" || a.task.Kind == "polystrata" || a.task.Kind == core.ManagedStrataInstallMode || a.task.Kind == "engine_update"
		bEngine := b.task.Kind == "engine" || b.task.Kind == "polystrata" || b.task.Kind == core.ManagedStrataInstallMode || b.task.Kind == "engine_update"
		if aEngine && !bEngine {
			return -1
		}
		if !aEngine && bEngine {
			return 1
		}
		return 0
	})
	tasks := make([]core.DownloadTask, len(ranked))
	for i, item := range ranked {
		tasks[i] = item.task
	}
	return tasks
}

func (s *viewState) downloadsView(c *ui.Context) {
	tasks := s.orderedDownloads()
	if len(tasks) == 0 {
		ui.Text(c, tr(c, "downloads.tasks.empty"))
		return
	}
	list := ui.Column(c.Key("downloads-task-list")).FillWidth()
	items := beginStaggerList(c, list, 0)
	list.Children(func() {
		for i, task := range tasks {
			idx, item := i, task
			itemKey := item.TaskId
			if itemKey == "" {
				itemKey = fmt.Sprintf("idx-%d-%s", idx, item.OutName)
			}
			items.item("dl-task-"+itemKey, func() {
				if idx > 0 {
					cardDivider(c)
				}
				s.downloadTaskCard(c, item)
			})
		}
		items.end()
	})
}

func downloadDisplayName(task core.DownloadTask) string {
	if task.DisplayName != "" {
		return task.DisplayName
	}
	return task.OutName
}

func formatDownloadBytes(v int64) string {
	switch {
	case v >= 1073741824:
		return fmt.Sprintf("%.2f GiB", float64(v)/1073741824)
	case v >= 1048576:
		return fmt.Sprintf("%.2f MiB", float64(v)/1048576)
	case v >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(v)/1024)
	default:
		return fmt.Sprintf("%d B", v)
	}
}

func formatDownloadETA(seconds float64) string {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 1 {
		return l10n.TR("downloads.eta.almost_done")
	}
	total := int64(math.Round(seconds))
	if total < 60 {
		return fmt.Sprintf("%ds", total)
	}
	if total < 3600 {
		return fmt.Sprintf("%dm %ds", total/60, total%60)
	}
	return fmt.Sprintf("%dh %dm", total/3600, (total%3600)/60)
}

func downloadStateColor(c *ui.Context, state string) ui.Color {
	switch state {
	case "done":
		return stateColor(c, stateSuccess)
	case "failed":
		return stateColor(c, stateDanger)
	case "downloading":
		return stateColor(c, stateActive)
	default:
		return stateColor(c, stateNeutral)
	}
}

func renderDownloadIconAndDot(c *ui.Context, dotKey, kind, iconHint, stage, state string, spinning bool, progress float64) {
	t := tokens(c)
	if kind == "engine" || kind == "engine_update" {
		engineIconBox(c, iconHint, 22, t.Radius.XS)
	} else {
		modelIconBox(c, iconHint, 22, t.Radius.XS)
	}
	ui.Box(c).Size(14, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if spinning {
			downloadStageDot(c, dotKey, stage, progress, 14)
		} else {
			ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Background(stateScale(c, downloadStateKind(state)).Solid)
		}
	})
}

func (s *viewState) downloadTaskCard(c *ui.Context, task core.DownloadTask) {
	if task.Kind == "polystrata" || task.Kind == "polystrata_model" || task.Kind == core.ManagedStrataInstallMode {
		s.polystrataDownloadTaskCard(c, task)
		return
	}
	t := tokens(c)
	kind := tr(c, "common.model")
	if task.Kind == "engine" {
		kind = tr(c, "common.engine")
	} else if task.Kind == "engine_update" {
		kind = tr(c, "downloads.kind.engine_update")
	}
	indeterminate := (task.Kind == "engine" && task.TotalBytes == nil && task.DownloadedBytes == 0 && task.BytesPerSecond == nil && task.Stage == "") || task.Kind == "engine_update"
	meta := downloadTaskMetaLine(c, task, indeterminate)
	metaMinW := tabularSampleWidth(c, "99.99 GiB / 99.99 GiB (100.0%) · 999.99 MiB/s · 59m 59s", t.Type.ShellLabel, 400)
	stateMinW := dotBadgeMinWidth(c, c.Theme().Rem(.86), 0,
		stateLabelFor(contextLocale(c), "downloading"), stateLabelFor(contextLocale(c), "done"),
		stateLabelFor(contextLocale(c), "failed"), stateLabelFor(contextLocale(c), "cancelled"),
		stateLabelFor(contextLocale(c), "queued"))
	ui.Column(c.Key(task.TaskId)).FillWidth().Gap(6).Padding(7, 0).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			dlName := downloadDisplayName(task)
			iconHint := dlName
			if task.Kind != "engine" && task.Kind != "engine_update" {
				iconHint = dlName + " " + task.OutName
			}
			dlProgress := -1.0
			if !indeterminate && task.TotalBytes != nil {
				dlProgress = progressValue(task.DownloadedBytes, task.TotalBytes)
			}
			renderDownloadIconAndDot(c, "dl-dots-"+task.TaskId, task.Kind, iconHint, task.Stage, task.State, task.State == "downloading", dlProgress)
			ui.Text(c, dlName).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
			inlineBadge(c, kind, stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
			inlineBadge(c, stateLabel(task.State), downloadStateKind(task.State), badgeOptions{Style: badgeSoft, Size: sizeSM}).MinWidth(stateMinW)
			ui.Box(c).Grow(1)
			if meta != "" {
				ui.Row(c).Shrink(0).MinWidth(metaMinW).Justify(ui.End).AlignItems(ui.Center).Children(func() {
					ui.Text(c, meta).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})
			}
			ui.Row(c).Shrink(0).MinWidth(76).MinHeight(t.Control.MD).Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				s.downloadActions(c, task)
			})
		})
		collapseReveal(c, "dl-progress-"+task.TaskId, task.State == "downloading" && task.TotalBytes != nil, 0, func() {
			progressBar(c, progressValue(task.DownloadedBytes, task.TotalBytes), tr(c, "downloads.progress.download_label")).Height(4)
		})
		collapseReveal(c, "dl-error-"+task.TaskId, task.Error != nil, 0, func() {
			s.downloadErrorView(c, task.Error)
		})
	})
}

func downloadTaskSamePinnedSource(a, b core.DownloadTask) bool {
	return a.Kind == b.Kind && a.SourceUrl != "" && a.SourceUrl == b.SourceUrl
}

func (s *viewState) downloadTaskInCurrentWorkspace(task core.DownloadTask) bool {
	if task.Kind == "polystrata" || task.Kind == "polystrata_model" {
		return true
	}
	root := emptyText(s.settings.Effective.ModelsRoot)
	if task.Kind == "engine" {
		if s.service != nil && s.service.BoundPaths() != nil {
			root = s.service.BoundPaths().Engines
		} else if ws := emptyText(s.settings.Effective.WorkspaceRoot); ws != "" {
			root = filepath.Join(ws, "engines")
		} else {
			root = ""
		}
	}
	if root == "" || task.OutDir == "" {
		return true
	}
	if !filepath.IsAbs(task.OutDir) {
		return false
	}
	if s.preview != nil {
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(task.OutDir))
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	_, err := core.Resolve(root, task.OutDir)
	return err == nil
}

func (s *viewState) downloadRetryActive(task core.DownloadTask) bool {
	for _, other := range s.downloads {
		if other.TaskId == task.TaskId || other.State != "downloading" {
			continue
		}
		if (task.Kind == "polystrata" || task.Kind == "polystrata_model") &&
			(other.Kind == "polystrata" || other.Kind == "polystrata_model") {
			return true
		}
		if downloadTaskSamePinnedSource(task, other) && s.downloadTaskInCurrentWorkspace(other) {
			return true
		}
	}
	return false
}

func (s *viewState) downloadActions(c *ui.Context, task core.DownloadTask) {
	pendingHere := s.pendingDestructive.kind == string(destructiveCancelDownload) && s.pendingDestructive.id == task.TaskId
	if task.State == "downloading" || pendingHere {
		if s.destructiveAction(c, destructiveOption{
			kind: destructiveCancelDownload, id: task.TaskId, label: tr(c, "common.action.cancel_download"),
			confirmLabel: tr(c, "downloads.action.cancel_confirm"), prompt: tr(c, "downloads.action.cancel_prompt"), disabled: s.busy,
		}) && !s.simulate(previewCancelDownload{id: task.TaskId}) {
			s.workDownload(func() (string, *core.ApiError) {
				_, e := s.service.CancelDownload(task.TaskId)
				return l10n.TR("downloads.toast.cancel_requested"), e
			})
		}
	}
	if task.State != "failed" && task.State != "cancelled" {
		return
	}
	if task.Kind != "engine_update" {
		btnKey, toastKey := "downloads.action.recreate", "downloads.toast.recreated"
		if task.State == "cancelled" {
			btnKey, toastKey = "downloads.action.resume", "downloads.toast.resumed"
		}
		button(c, tr(c, btnKey)).Disabled(s.busy || s.downloadRetryActive(task)).OnClick(func() {
			if s.simulate(previewRetryDownload{id: task.TaskId}) {
				return
			}
			s.workDownload(func() (string, *core.ApiError) {
				_, e := s.service.RetryDownload(task.TaskId)
				return l10n.TR(toastKey), e
			})
		})
	}
	dismissLabel := tr(c, "downloads.action.dismiss")
	outlineIconButton(c, remixicon.X, dismissLabel).
		Label(dismissLabel + " · " + downloadDisplayName(task)).
		OnClick(func() { s.dismissDownloadTask(task) })
}

func readLogTail(path string, maxBytes int64) string {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	offset := int64(0)
	if info.Size() > maxBytes {
		offset = info.Size() - maxBytes
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(buf) == 0 {
		return ""
	}
	if offset > 0 {
		for len(buf) > 0 && !utf8.Valid(buf[:1]) && !utf8.RuneStart(buf[0]) {
			buf = buf[1:]
		}
	}
	return strings.TrimSpace(string(buf))
}
