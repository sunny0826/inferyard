package pages

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type polystrataSelectionTarget struct {
	installationPath string
	modelConfigPath  string
	initialEngine    string
	initialModel     string
}

func cleanMatchPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

var polystrataPhaseLabelKeys = []string{
	"downloads.polystrata.phase.preflight",
	"downloads.polystrata.phase.runtime",
	"downloads.polystrata.phase.setup",
	"downloads.polystrata.phase.model_verify",
}

func polystrataPhaseLabels(c *ui.Context) []string {
	out := make([]string, len(polystrataPhaseLabelKeys))
	for i, key := range polystrataPhaseLabelKeys {
		out[i] = tr(c, key)
	}
	return out
}

func polystrataPhaseIndex(task core.DownloadTask) int {
	if task.State == "done" {
		return len(polystrataPhaseLabelKeys)
	}
	if task.Step != nil && (task.StepTotal == nil || *task.StepTotal == len(polystrataPhaseLabelKeys)) &&
		*task.Step >= 1 && *task.Step <= len(polystrataPhaseLabelKeys) {
		return *task.Step - 1
	}
	switch task.Stage {
	case "preflight":
		return 0
	case "downloading_runtime", "extracting":
		return 1
	case "setup_engine":
		return 2
	case "downloading_model", "verifying", "verifying_installation":
		return 3
	default:
		if task.Step != nil && *task.Step > 0 {
			return min(max(*task.Step-1, 0), len(polystrataPhaseLabelKeys)-1)
		}
		return 0
	}
}

func polystrataStateLabel(state string) string {
	if state == "downloading" {
		return l10n.TR("downloads.badge.installing")
	}
	return stateLabel(state)
}

func blockerBytesPtr(v any) *int64 {
	switch n := v.(type) {
	case int64:
		if n >= 0 {
			val := n
			return &val
		}
	case int:
		if n >= 0 {
			val := int64(n)
			return &val
		}
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n <= math.MaxInt64 {
			val := int64(n)
			return &val
		}
	case json.Number:
		if val, err := n.Int64(); err == nil && val >= 0 {
			return &val
		}
		if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && f <= math.MaxInt64 {
			val := int64(f)
			return &val
		}
	}
	return nil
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
	if item.message != "" {
		return item.message
	}
	return item.code
}

func formatPreflightBlockerText(item preflightBlockerItem) string {
	base := strings.TrimSpace(preflightBlockerBaseText(item))
	if item.requiredBytes == nil && item.freeBytes == nil {
		return base
	}
	prefix := strings.TrimSuffix(base, ".")
	prefix = strings.TrimSuffix(prefix, l10n.T(l10n.LanguageZhHans, "downloads.punctuation.period"))
	switch {
	case item.freeBytes != nil && item.requiredBytes != nil:
		return l10n.TRf("downloads.blocker.disk_free_and_required", "prefix", prefix, "free", formatDownloadBytes(*item.freeBytes), "required", formatDownloadBytes(*item.requiredBytes))
	case item.requiredBytes != nil:
		return l10n.TRf("downloads.blocker.disk_required", "prefix", prefix, "required", formatDownloadBytes(*item.requiredBytes))
	default:
		return l10n.TRf("downloads.blocker.disk_free", "prefix", prefix, "free", formatDownloadBytes(*item.freeBytes))
	}
}

func (s *viewState) polystrataDownloadTaskCard(c *ui.Context, task core.DownloadTask) {
	t := tokens(c)
	stageText := downloadStageLabel(task.Stage)
	if stageText == "" {
		stageText = polystrataStateLabel(task.State)
	}
	stepVal, stepSub := stageText, ""
	if task.Step != nil && task.StepTotal != nil && *task.StepTotal > 0 {
		stepVal = fmt.Sprintf("%d / %d", *task.Step, *task.StepTotal)
		stepSub = stageText
	}
	hasByteProgress := task.TotalBytes != nil && *task.TotalBytes > 0
	hasPercent := task.Percent != nil
	progressVal, progressSub := stageText, ""
	switch {
	case hasByteProgress:
		pct := progressValue(task.DownloadedBytes, task.TotalBytes) * 100
		if hasPercent {
			pct = math.Max(0, math.Min(100, *task.Percent))
		} else if pct < 0 {
			pct = 0
		}
		progressVal = fmt.Sprintf("%s / %s", formatDownloadBytes(task.DownloadedBytes), formatDownloadBytes(*task.TotalBytes))
		progressSub = fmt.Sprintf("%.1f%%", pct)
	case hasPercent:
		progressVal = fmt.Sprintf("%.0f%%", math.Max(0, math.Min(100, *task.Percent)))
	case task.DownloadedBytes > 0:
		progressVal = formatDownloadBytes(task.DownloadedBytes)
	}
	rateVal, rateSub := "—", ""
	if task.BytesPerSecond != nil {
		rateVal = formatRate(*task.BytesPerSecond)
		if task.State == "downloading" && hasByteProgress && *task.BytesPerSecond > 0 && task.DownloadedBytes < *task.TotalBytes {
			rateSub = trf(c, "downloads.eta.remaining", "eta", formatDownloadETA(float64(*task.TotalBytes-task.DownloadedBytes)/(*task.BytesPerSecond)))
		}
	}
	metrics := []taskMetric{
		{tr(c, "downloads.metric.step"), stepVal, stepSub},
		{tr(c, "downloads.metric.progress"), progressVal, progressSub},
		{tr(c, "downloads.metric.rate"), rateVal, rateSub},
	}

	color := downloadStateColor(c, task.State)
	pendingHere := s.pendingDestructive.kind == string(destructiveCancelDownload) && s.pendingDestructive.id == task.TaskId
	headerRight := func() {
		if task.State == "downloading" || pendingHere {
			s.polystrataInstallHeaderAction(c, task)
			return
		}
		ui.Row(c).MinHeight(t.Control.SM).AlignItems(ui.Center).Children(func() {
			statusBadge(c, polystrataStateLabel(task.State), color).MinHeight(t.Control.SM).AlignSelf(ui.Center)
		})
	}
	var actions func()
	if task.State == "done" || task.State == "failed" || task.State == "cancelled" {
		actions = func() { s.polystrataDownloadActions(c, task) }
	}
	detailText := strings.TrimSpace(emptyText(task.Detail))
	logPath := strings.TrimSpace(emptyText(task.LogPath))
	ui.Column(c.Key(task.TaskId)).Children(func() {
		taskCard(c, taskCardOptions{
			kind: tr(c, "downloads.polystrata.task_kind"), name: downloadDisplayName(task), state: polystrataStateLabel(task.State), color: color,
			active:      false,
			metrics:     metrics,
			headerRight: headerRight,
			notice: func() {
				collapseReveal(c, "polystrata-live-progress-"+task.TaskId, task.State == "downloading", t.Density.Stack, func() {
					phaseProgress(c, phaseProgressOptions{
						Labels:   polystrataPhaseLabels(c),
						Current:  polystrataPhaseIndex(task),
						RowLabel: tr(c, "downloads.polystrata.phase_row_label"),
					})
					ratio := float64(-1)
					barLabel := tr(c, "common.task.download_activity")
					if hasPercent {
						ratio = math.Max(0, math.Min(1, *task.Percent/100))
						barLabel = tr(c, "downloads.progress.install_label")
						if hasByteProgress {
							barLabel = tr(c, "downloads.progress.download_label")
						}
					} else if hasByteProgress {
						ratio = progressValue(task.DownloadedBytes, task.TotalBytes)
						barLabel = tr(c, "downloads.progress.download_label")
					}
					progressBar(c, ratio, barLabel).Height(t.Density.Tight)
				})
				collapseReveal(c, "polystrata-detail-"+task.TaskId, detailText != "", 0, func() {
					ui.Text(c, detailText).SingleLine().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				})
				collapseReveal(c, "polystrata-log-wrap-"+task.TaskId, logPath != "", 0, func() {
					s.polystrataInstallLogSection(c, task.TaskId, logPath)
				})
				collapseReveal(c, "polystrata-error-"+task.TaskId, task.Error != nil, 0, func() {
					s.downloadErrorView(c, task.Error)
				})
				s.polystrataRuntimeProxyGuidance(c, task)
			},
			actions: actions,
		})
	})
}

func (s *viewState) polystrataDownloadActions(c *ui.Context, task core.DownloadTask) {
	t := tokens(c)
	if task.State == "done" {
		if primaryButton(c, tr(c, "downloads.polystrata.go_benchmark")).Disabled(s.busy).Clicked() {
			s.startBenchmarkFromPolystrataTask(task)
		}
		return
	}
	if task.State != "failed" && task.State != "cancelled" {
		return
	}
	retryDisabled := s.busy || s.downloadRetryActive(task)
	retryLabel := tr(c, "downloads.polystrata.retry_install")
	retryDoneKey := "downloads.polystrata.toast.retried"
	if task.State == "cancelled" {
		retryLabel = tr(c, "downloads.polystrata.resume_install")
		retryDoneKey = "downloads.polystrata.toast.resumed"
	}
	ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
		if primaryButton(c, retryLabel).Disabled(retryDisabled).Clicked() {
			if s.simulate(previewRetryDownload{id: task.TaskId}) {
				return
			}
			s.workDownload(func() (string, *core.ApiError) {
				_, e := s.service.RetryDownload(task.TaskId)
				return l10n.TR(retryDoneKey), e
			})
		}
		if outlineButton(c, tr(c, "downloads.polystrata.change_option")).Disabled(s.busy).Clicked() {
			s.openPolystrataRecoveryDrawer(task)
		}
		dismissLabel := tr(c, "downloads.action.dismiss")
		outlineIconButton(c, remixicon.X, dismissLabel).
			Label(dismissLabel + " · " + downloadDisplayName(task)).
			OnClick(func() { s.dismissDownloadTask(task) })
	})
}

func (s *viewState) startBenchmarkFromPolystrataTask(task core.DownloadTask) {
	run := func() {
		wantInst := cleanMatchPath(emptyText(task.InstallationPath))
		if wantInst == "" {
			wantInst = cleanMatchPath(emptyText(task.EnginePath))
		}
		wantModel := cleanMatchPath(emptyText(task.ModelConfigPath))
		engineMatched, modelMatched := s.applyPolystrataSelection(wantInst, wantModel)
		if (!engineMatched || !modelMatched) && s.service != nil && s.preview == nil {
			s.pendingPolystrataSelection = &polystrataSelectionTarget{
				installationPath: wantInst,
				modelConfigPath:  wantModel,
				initialEngine:    s.engine,
				initialModel:     s.model,
			}
			go s.refresh(true)
		} else {
			s.pendingPolystrataSelection = nil
		}
		if !s.roundWorkActive() && s.running() == nil {
			s.clearBenchmark()
			if s.speed != nil {
				s.speed.current, s.speed.opened = nil, nil
				s.speed.selected, s.speed.sweep = false, false
			}
			s.task.stage = "prepare_candidate"
			s.focusedRun = ""
			s.resumeSource = nil
			s.detailMu.Lock()
			s.requestedDetail = ""
			s.detailMu.Unlock()
			s.failure = nil
		}
		s.benchFlowOpen = true
		s.navigateToNow("benchmarks", "")
	}
	if s.guardLeaveSettings("benchmarks", run) {
		return
	}
	run()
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
	engineMatched, modelMatched := s.applyPolystrataSelection(pending.installationPath, pending.modelConfigPath)
	if engineMatched && modelMatched {
		s.pendingPolystrataSelection = nil
	} else {
		pending.initialEngine = s.engine
		pending.initialModel = s.model
	}
	return true
}

func (s *viewState) applyPolystrataSelection(wantInst, wantModel string) (bool, bool) {
	engineMatched := wantInst == ""
	modelMatched := wantModel == ""

	selectedEngine := ""
	fallbackEligible := ""
	fallbackPoly := ""
	var selectedAssetEng, fallbackEligibleEng, fallbackPolyEng core.EngineAsset
	for _, eng := range s.registry.Engines {
		if s.eligibility(eng.Name).State == core.EngineCheckIneligible {
			continue
		}
		if wantInst != "" && cleanMatchPath(eng.Path) == wantInst {
			selectedEngine = eng.Name
			selectedAssetEng = eng
			engineMatched = true
			break
		}
		if eng.Family == "polystrata" {
			if s.eligibility(eng.Name).State == core.EngineCheckEligible && fallbackEligible == "" {
				fallbackEligible = eng.Name
				fallbackEligibleEng = eng
			} else if fallbackPoly == "" {
				fallbackPoly = eng.Name
				fallbackPolyEng = eng
			}
		}
	}
	if selectedEngine == "" {
		if fallbackEligible != "" {
			selectedEngine = fallbackEligible
			selectedAssetEng = fallbackEligibleEng
		} else if fallbackPoly != "" {
			selectedEngine = fallbackPoly
			selectedAssetEng = fallbackPolyEng
		}
	}
	if selectedEngine == "" {
		s.engine, s.model = "", ""
		return engineMatched, modelMatched
	}
	s.engine = selectedEngine

	selectedModel := ""
	fallbackPack := ""
	var selectedAsset, fallbackAsset core.ModelAsset
	for _, m := range s.registry.Models {
		if !m.Available {
			continue
		}
		if wantModel != "" && cleanMatchPath(m.Path) == wantModel {
			selectedModel = m.Name
			selectedAsset = m
			modelMatched = true
			break
		}
		if m.Format == "strata_pack" && fallbackPack == "" {
			fallbackPack = m.Name
			fallbackAsset = m
		}
	}
	if selectedModel == "" && wantModel == "" && fallbackPack != "" {
		selectedModel = fallbackPack
		selectedAsset = fallbackAsset
		modelMatched = true
	}
	if selectedModel != "" && compatibleBenchmarkEngine(selectedAsset, selectedAssetEng) {
		s.model = selectedModel
	} else {
		s.model = ""
	}
	return engineMatched, modelMatched
}

func (s *viewState) openPolystrataRecoveryDrawer(task core.DownloadTask) {
	fam, ok := s.engineCatalogRegistry().FamilyByID("polystrata")
	if !ok || len(fam.Releases) == 0 {
		return
	}
	st := s.ensureDownloadsUI()
	if src := strings.TrimSpace(task.ModelSource); src != "" {
		st.setPolystrataModelSource(src)
	}
	hostPlatform := s.downloadsHostPlatform()
	releases := fam.ReleasesForPlatform(hostPlatform, false)
	if len(releases) == 0 {
		releases = fam.Releases
	}
	rel := resolveEngineRelease(st.selectedRelease[fam.ID], releases)
	build := pickEngineBuildForPlatform(st, fam.ID, rel, hostPlatform)

	parts := strings.Split(task.DisplayName, " · ")
	if len(parts) >= 2 && strings.TrimSpace(parts[0]) == "PolyStrata" {
		wantFamily := strings.TrimSpace(parts[1])
		wantModel := ""
		if len(parts) >= 3 {
			wantModel = strings.TrimSpace(parts[2])
		}
		for _, opt := range s.polystrataDrawerOptions(hostPlatform) {
			if strings.EqualFold(opt.Family, wantFamily) && (wantModel == "" || strings.EqualFold(opt.Size, wantModel)) {
				st.polystrataDrawerModelID = opt.ModelID
				break
			}
		}
	}
	s.openPolystrataConfigDrawer(fam.ID, rel.ID, build.Platform, build.ID)
}
