package pages

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/l10n"
)

type polystrataSelectionTarget struct {
	installationPath, modelConfigPath, initialEngine, initialModel string
}

func cleanMatchPath(p string) string {
	if trimmed := strings.TrimSpace(p); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	return ""
}

var (
	polystrataPhaseLabelKeys      = []string{"downloads.polystrata.phase.preflight", "downloads.polystrata.phase.runtime", "downloads.polystrata.phase.setup", "downloads.polystrata.phase.verify"}
	polystrataModelPhaseLabelKeys = []string{"downloads.polystrata.phase.preflight", "common.action.download_model", "downloads.polystrata.phase.verify"}
)

func polystrataTaskPhaseKeys(task core.DownloadTask) []string {
	return pick(task.Kind == "polystrata_model", polystrataModelPhaseLabelKeys, polystrataPhaseLabelKeys)
}

func polystrataPhaseLabels(c *ui.Context, task core.DownloadTask) []string {
	keys := polystrataTaskPhaseKeys(task)
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = tr(c, key)
	}
	return out
}

func polystrataPhaseIndex(task core.DownloadTask) int {
	n := len(polystrataTaskPhaseKeys(task))
	if task.State == "done" {
		return n
	}
	if task.Step != nil && (task.StepTotal == nil || *task.StepTotal == n) && *task.Step >= 1 && *task.Step <= n {
		return *task.Step - 1
	}
	if task.Kind == "polystrata_model" {
		switch task.Stage {
		case "preflight":
			return 0
		case "downloading_model", "setup_engine":
			return 1
		case "verifying", "verifying_installation":
			return 2
		}
	} else {
		switch task.Stage {
		case "preflight":
			return 0
		case "downloading_runtime", "extracting":
			return 1
		case "setup_engine":
			return 2
		case "downloading_model", "verifying", "verifying_installation":
			return 3
		}
	}
	if task.Step != nil && *task.Step > 0 {
		return min(max(*task.Step-1, 0), n-1)
	}
	return 0
}

func polystrataStateLabel(state string) string {
	if state == "downloading" {
		return l10n.TR("downloads.badge.installing")
	}
	return stateLabel(state)
}

var downloadFailureStageKeys = map[string]string{
	"token": "downloads.failure_stage.token", "listing": "downloads.failure_stage.listing",
	"download_open": "downloads.failure_stage.download_open",
	"download_body": "downloads.failure_stage.download_body", "disk_write": "downloads.failure_stage.disk_write",
	"checksum": "downloads.failure_stage.checksum", "verify": "downloads.failure_stage.checksum",
}

func downloadFailureStageLabel(stage string) string {
	if key, ok := downloadFailureStageKeys[stage]; ok {
		return l10n.TR(key)
	}
	return cmp.Or(downloadStageLabel(stage), stage)
}

func remainingDownloadErrorDetails(details map[string]any) map[string]any {
	if len(details) == 0 {
		return nil
	}
	failureStage, _ := details["failure_stage"].(string)
	extra := map[string]any{}
	for k, v := range details {
		switch k {
		case "failure_cause", "failure_stage", "blockers", "detail", "log_tail", "output_tail", "output", internalErrorScopeKey:
			continue
		}
		if k == "stage" && failureStage != "" {
			if stage, ok := v.(string); ok && stage == failureStage {
				continue
			}
		}
		if k == "reason" {
			if reason, ok := v.(string); ok && reason != "" {
				extra[l10n.TR("downloads.error.reason_key")] = cmp.Or(conflictReasonLabel(reason), human(reason))
				continue
			}
		}
		extra[k] = v
	}
	return extra
}

type preflightBlockerItem struct {
	code, message, fixCommand string
	requiredBytes, freeBytes  *int64
}

func extractPreflightBlockers(details map[string]any) []preflightBlockerItem {
	raw := details["blockers"]
	if raw == nil {
		return nil
	}
	var out []preflightBlockerItem
	appendMap := func(m map[string]any) {
		msg, _ := m["message"].(string)
		code, _ := m["code"].(string)
		fix, _ := m["fix_command"].(string)
		if strings.TrimSpace(msg) == "" && strings.TrimSpace(code) == "" {
			return
		}
		out = append(out, preflightBlockerItem{
			code: strings.TrimSpace(code), message: strings.TrimSpace(msg), fixCommand: strings.TrimSpace(fix),
			requiredBytes: blockerBytesPtr(m["required_bytes"]), freeBytes: blockerBytesPtr(m["free_bytes"]),
		})
	}
	switch list := raw.(type) {
	case []map[string]any:
		for _, m := range list {
			appendMap(m)
		}
	case []any:
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				appendMap(m)
			}
		}
	}
	return out
}

func blockerBytesPtr(v any) *int64 {
	var val int64
	switch n := v.(type) {
	case int64:
		if n < 0 {
			return nil
		}
		val = n
	case int:
		if n < 0 {
			return nil
		}
		val = int64(n)
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > math.MaxInt64 {
			return nil
		}
		val = int64(n)
	case json.Number:
		if parsed, err := n.Int64(); err == nil && parsed >= 0 {
			val = parsed
		} else if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && f <= math.MaxInt64 {
			val = int64(f)
		} else {
			return nil
		}
	default:
		return nil
	}
	return &val
}

func preflightBlockerBaseText(item preflightBlockerItem) string {
	if item.code != "" {
		if msg, ok := humanKnown(item.code); ok {
			return msg
		}
		if label := deviceLabel(item.code); label != "" && label != item.code {
			return label
		}
	}
	return cmp.Or(item.message, item.code)
}

func formatPreflightBlockerText(item preflightBlockerItem) string {
	base := strings.TrimSpace(preflightBlockerBaseText(item))
	if item.requiredBytes == nil && item.freeBytes == nil {
		return base
	}
	prefix := strings.TrimSuffix(strings.TrimSuffix(base, "."), l10n.T(l10n.LanguageZhHans, "downloads.punctuation.period"))
	switch {
	case item.freeBytes != nil && item.requiredBytes != nil:
		return l10n.TRf("downloads.blocker.disk_free_and_required", "prefix", prefix, "free", formatDownloadBytes(*item.freeBytes), "required", formatDownloadBytes(*item.requiredBytes))
	case item.requiredBytes != nil:
		return l10n.TRf("downloads.blocker.disk_required", "prefix", prefix, "required", formatDownloadBytes(*item.requiredBytes))
	default:
		return l10n.TRf("downloads.blocker.disk_free", "prefix", prefix, "free", formatDownloadBytes(*item.freeBytes))
	}
}

func polystrataProgressMetric(task core.DownloadTask, stageText string) (string, string) {
	hasByteProgress, hasPercent := task.TotalBytes != nil && *task.TotalBytes > 0, task.Percent != nil
	switch {
	case hasByteProgress:
		pct := max(0, progressValue(task.DownloadedBytes, task.TotalBytes)*100)
		if hasPercent {
			pct = math.Max(0, math.Min(100, *task.Percent))
		}
		return fmt.Sprintf("%s / %s", formatDownloadBytes(task.DownloadedBytes), formatDownloadBytes(*task.TotalBytes)), fmt.Sprintf("%.1f%%", pct)
	case hasPercent:
		return fmt.Sprintf("%.0f%%", math.Max(0, math.Min(100, *task.Percent))), ""
	case task.DownloadedBytes > 0:
		return formatDownloadBytes(task.DownloadedBytes), ""
	default:
		return stageText, ""
	}
}

func polystrataRateMetric(c *ui.Context, task core.DownloadTask) (string, string) {
	if task.BytesPerSecond == nil {
		return "—", ""
	}
	rateVal := formatRate(*task.BytesPerSecond)
	hasByteProgress := task.TotalBytes != nil && *task.TotalBytes > 0
	if task.State == "downloading" && hasByteProgress && *task.BytesPerSecond > 0 && task.DownloadedBytes < *task.TotalBytes {
		eta := formatDownloadETA(float64(*task.TotalBytes-task.DownloadedBytes) / (*task.BytesPerSecond))
		return rateVal, trf(c, "downloads.eta.remaining", "eta", eta)
	}
	return rateVal, ""
}

func polystrataTaskMetrics(c *ui.Context, task core.DownloadTask) []taskMetric {
	stageText := cmp.Or(downloadStageLabel(task.Stage), polystrataStateLabel(task.State))
	stepVal, stepSub := stageText, ""
	if task.Step != nil && task.StepTotal != nil && *task.StepTotal > 0 {
		stepVal, stepSub = fmt.Sprintf("%d / %d", *task.Step, *task.StepTotal), stageText
	}
	progressVal, progressSub := polystrataProgressMetric(task, stageText)
	rateVal, rateSub := polystrataRateMetric(c, task)
	return []taskMetric{
		{tr(c, "downloads.metric.step"), stepVal, stepSub},
		{tr(c, "downloads.metric.progress"), progressVal, progressSub},
		{tr(c, "downloads.metric.rate"), rateVal, rateSub},
	}
}

func polystrataTaskKindLabel(c *ui.Context, kind string) string {
	switch kind {
	case core.ManagedStrataInstallMode:
		return tr(c, "downloads.strata.task_kind")
	case "polystrata_model":
		return tr(c, "common.model")
	default:
		return tr(c, "downloads.polystrata.task_kind")
	}
}

func polystrataProgressBarValues(c *ui.Context, task core.DownloadTask) (float64, string) {
	hasByteProgress := task.TotalBytes != nil && *task.TotalBytes > 0
	if task.Percent != nil {
		ratio := math.Max(0, math.Min(1, *task.Percent/100))
		return ratio, tr(c, pick(hasByteProgress, "downloads.progress.download_label", "downloads.progress.install_label"))
	}
	if hasByteProgress {
		return progressValue(task.DownloadedBytes, task.TotalBytes), tr(c, "downloads.progress.download_label")
	}
	return -1, tr(c, "common.task.download_activity")
}

func (s *viewState) polystrataDownloadNotice(c *ui.Context, task core.DownloadTask) {
	t := tokens(c)
	detailText, logPath := strings.TrimSpace(emptyText(task.Detail)), strings.TrimSpace(emptyText(task.LogPath))
	collapseReveal(c, "polystrata-live-progress-"+task.TaskId, task.State == "downloading", t.Density.Stack, func() {
		phaseProgress(c, phaseProgressOptions{
			Labels: polystrataPhaseLabels(c, task), Current: polystrataPhaseIndex(task),
			RowLabel: tr(c, "downloads.polystrata.phase_row_label"),
		})
		ratio, barLabel := polystrataProgressBarValues(c, task)
		progressBar(c, ratio, barLabel).Height(t.Density.Tight)
	})
	collapseReveal(c, "polystrata-detail-"+task.TaskId, detailText != "", 0, func() {
		detailEl := secondaryCaption(c, detailText).MinWidth(0).MaxLines(2)
		studioTooltipIfTruncated(c, detailEl, detailText, detailText, t.Type.Caption, false)
	})
	collapseReveal(c, "polystrata-log-wrap-"+task.TaskId, logPath != "", 0, func() {
		s.polystrataInstallLogSection(c, task.TaskId, logPath)
	})
	collapseReveal(c, "polystrata-error-"+task.TaskId, task.Error != nil, 0, func() {
		s.downloadErrorView(c, task.Error)
	})
	if task.Kind != core.ManagedStrataInstallMode {
		s.polystrataRuntimeProxyGuidance(c, task)
	}
}

func polystrataHeaderPillMinWidth(c *ui.Context) float32 {
	t, theme := tokens(c), c.Theme()
	wCancel, _ := c.MeasureText(0, ui.Span{Text: tr(c, "downloads.polystrata.cancel_install"), Size: t.Type.Caption, Weight: 700})
	wInstall, _ := c.MeasureText(0, ui.Span{Text: tr(c, "downloads.badge.installing"), Size: t.Type.Caption, Weight: 700})
	return max(float32(100), float32(math.Ceil(float64(max(wCancel, wInstall)+12+theme.Space(1.5)+theme.Space(5.25)+4))))
}

func (s *viewState) polystrataDownloadTaskCard(c *ui.Context, task core.DownloadTask) {
	t := tokens(c)
	color := downloadStateColor(c, task.State)
	pendingHere := s.pendingDestructive.kind == string(destructiveCancelDownload) && s.pendingDestructive.id == task.TaskId
	headerRight := func() {
		if task.State == "downloading" || pendingHere {
			s.polystrataInstallHeaderAction(c, task)
			return
		}
		ui.Row(c).MinHeight(t.Control.SM).AlignItems(ui.Center).Children(func() {
			statusBadge(c, polystrataStateLabel(task.State), color).MinWidth(polystrataHeaderPillMinWidth(c)).MinHeight(t.Control.SM).AlignSelf(ui.Center)
		})
	}
	var actions func()
	if task.State == "done" || task.State == "failed" || task.State == "cancelled" {
		actions = func() { s.polystrataDownloadActions(c, task) }
	}
	ui.Column(c.Key(task.TaskId)).Children(func() {
		taskCard(c, taskCardOptions{
			kind:        polystrataTaskKindLabel(c, task.Kind),
			name:        downloadDisplayName(task),
			state:       polystrataStateLabel(task.State),
			color:       color,
			metrics:     polystrataTaskMetrics(c, task),
			headerRight: headerRight,
			actions:     actions,
			notice:      func() { s.polystrataDownloadNotice(c, task) },
		})
	})
}

func (s *viewState) polystrataDownloadActions(c *ui.Context, task core.DownloadTask) {
	t := tokens(c)
	if task.State == "done" {
		primaryButton(c, tr(c, "downloads.polystrata.go_benchmark")).Disabled(s.busy).OnClick(func() {
			s.startBenchmarkFromPolystrataTask(task)
		})
		return
	}
	if task.State != "failed" && task.State != "cancelled" {
		return
	}
	cancelled := task.State == "cancelled"
	retryLabel := tr(c, pick(cancelled, "downloads.polystrata.resume_install", "downloads.polystrata.retry_install"))
	retryDoneKey := pick(cancelled, "downloads.polystrata.toast.resumed", "downloads.polystrata.toast.retried")
	hWrapCenter(c, t.Density.Tight, func() {
		primaryButton(c, retryLabel).Disabled(s.busy || s.downloadRetryActive(task)).OnClick(func() {
			s.workDownload(func() (string, *core.ApiError) {
				_, e := s.service.RetryDownload(task.TaskId)
				return l10n.TR(retryDoneKey), e
			})
		})
		dismissLabel := tr(c, "downloads.action.dismiss")
		outlineIconButton(c, remixicon.X, dismissLabel).
			Label(dismissLabel + " · " + downloadDisplayName(task)).
			OnClick(func() { s.dismissDownloadTask(task) })
	})
}

func (s *viewState) startBenchmarkFromPolystrataTask(task core.DownloadTask) {
	run := func() {
		wantInst := cmp.Or(cleanMatchPath(emptyText(task.InstallationPath)), cleanMatchPath(emptyText(task.EnginePath)))
		wantModel := cleanMatchPath(emptyText(task.ModelConfigPath))
		engineMatched, modelMatched := s.applyPolystrataSelection(wantInst, wantModel)
		if (!engineMatched || !modelMatched) && s.service != nil {
			s.pendingPolystrataSelection = &polystrataSelectionTarget{
				installationPath: wantInst, modelConfigPath: wantModel,
				initialEngine: s.engine, initialModel: s.model,
			}
			go s.refresh(true)
		} else {
			s.pendingPolystrataSelection = nil
		}
		if !s.roundWorkActive() && s.running() == nil {
			s.clearBenchmark()
			if s.speed != nil {
				s.speed.current, s.speed.opened, s.speed.selected, s.speed.sweep = nil, nil, false, false
			}
			s.task.stage, s.focusedRun, s.resumeSource, s.failure = "prepare_candidate", "", nil, nil
			s.detailMu.Lock()
			s.requestedDetail = ""
			s.detailMu.Unlock()
		}
		s.benchFlowOpen = true
		s.navigateToNow("benchmarks", "")
	}
	if !s.guardLeaveSettings("benchmarks", run) {
		run()
	}
}

func (s *viewState) applyPendingPolystrataSelection(prevEngineName, prevModelName string) bool {
	pending := s.pendingPolystrataSelection
	if pending == nil {
		return false
	}
	if prevEngineName != pending.initialEngine || prevModelName != pending.initialModel {
		s.pendingPolystrataSelection = nil
		return false
	}
	if engineMatched, modelMatched := s.applyPolystrataSelection(pending.installationPath, pending.modelConfigPath); engineMatched && modelMatched {
		s.pendingPolystrataSelection = nil
	} else {
		pending.initialEngine, pending.initialModel = s.engine, s.model
	}
	return true
}

func (s *viewState) applyPolystrataSelection(wantInst, wantModel string) (bool, bool) {
	engineMatched, modelMatched := wantInst == "", wantModel == ""
	var selectedEng, fallbackEligible, fallbackPoly *core.EngineAsset
	for i := range s.registry.Engines {
		eng := &s.registry.Engines[i]
		if s.eligibility(eng.Name).State == core.EngineCheckIneligible {
			continue
		}
		if wantInst != "" && cleanMatchPath(eng.Path) == wantInst {
			selectedEng, engineMatched = eng, true
			break
		}
		if eng.Family == "polystrata" {
			if s.eligibility(eng.Name).State == core.EngineCheckEligible && fallbackEligible == nil {
				fallbackEligible = eng
			} else if fallbackPoly == nil {
				fallbackPoly = eng
			}
		}
	}
	if selectedEng == nil {
		selectedEng = pick(fallbackEligible != nil, fallbackEligible, fallbackPoly)
	}
	if selectedEng == nil {
		s.engine, s.model = "", ""
		return engineMatched, modelMatched
	}
	s.engine = selectedEng.Name

	var selectedModel, fallbackPack *core.ModelAsset
	for i := range s.registry.Models {
		m := &s.registry.Models[i]
		if !m.Available {
			continue
		}
		if wantModel != "" && cleanMatchPath(m.Path) == wantModel {
			selectedModel, modelMatched = m, true
			break
		}
		if m.Format == "strata_pack" && fallbackPack == nil {
			fallbackPack = m
		}
	}
	if selectedModel == nil && wantModel == "" && fallbackPack != nil {
		selectedModel, modelMatched = fallbackPack, true
	}
	if selectedModel != nil && s.compatibleBenchmarkEngineForView(*selectedModel, *selectedEng) {
		s.model = selectedModel.Name
	} else {
		s.model = ""
	}
	return engineMatched, modelMatched
}
