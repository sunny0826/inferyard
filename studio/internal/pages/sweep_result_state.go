package pages

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type sweepResultState struct {
	openedID                string
	loadError               *core.ApiError
	table                   pageTableState
	expandedCmd             map[int]bool
	expandedLog             map[int]bool
	saveItemIndex           int
	saveNameDraft           string
	saveConfirmOverwrite    bool
	saveError               string
	continueConfirmID       string
	continueConfirmServices []string
	continuingID            string
	continueCancel          context.CancelFunc
	cancellingID            string
}

func (s *viewState) sweepResultUI() *sweepResultState {
	if s.sweepResult == nil {
		s.sweepResult = &sweepResultState{
			expandedCmd:   map[int]bool{},
			expandedLog:   map[int]bool{},
			saveItemIndex: -1,
		}
	}
	if s.sweepResult.expandedCmd == nil {
		s.sweepResult.expandedCmd = map[int]bool{}
	}
	if s.sweepResult.expandedLog == nil {
		s.sweepResult.expandedLog = map[int]bool{}
	}
	return s.sweepResult
}

func (s *viewState) openedSweepID() string {
	if s.sweepResult == nil {
		return ""
	}
	return s.sweepResult.openedID
}

func (s *viewState) openSweep(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	r := s.sweepResultUI()
	if r.openedID != id {
		r.openedID = id
		r.loadError = nil
		r.table = pageTableState{}
		r.expandedCmd = map[int]bool{}
		r.expandedLog = map[int]bool{}
		r.saveItemIndex = -1
		r.saveNameDraft = ""
		r.saveConfirmOverwrite = false
		r.saveError = ""
		if r.continueConfirmID != id {
			r.continueConfirmID = ""
			r.continueConfirmServices = nil
		}
	}
	s.selected = "benchmarks"
	s.benchFlowOpen = false
	s.benchmarksTab = benchmarksTabTasks
	if s.service != nil && s.preview == nil {
		if rec, apiErr := s.service.LoadSweep(id); apiErr == nil {
			r.loadError = nil
			s.upsertSweepRecord(rec)
		} else {
			r.loadError = apiErr
			s.removeSweepRecord(id)
		}
	}
}

func (s *viewState) removeSweepRecord(id string) {
	out := s.sweeps[:0]
	for _, rec := range s.sweeps {
		if rec.ID != id {
			out = append(out, rec)
		}
	}
	s.sweeps = out
}

func (s *viewState) openSweepReport(sweepID, reportPath string) {
	if reportPath == "" {
		return
	}
	s.openReport(reportPath)
	s.reportReturnSweepID = sweepID
}

func (s *viewState) closeSweep() {
	if s.sweepResult == nil {
		return
	}
	s.sweepResult.openedID = ""
	s.sweepResult.loadError = nil
	s.sweepResult.saveItemIndex = -1
	s.sweepResult.saveConfirmOverwrite = false
	s.sweepResult.saveError = ""
}

func (s *viewState) upsertSweepRecord(rec core.SweepRecord) {
	if rec.ID == "" {
		return
	}
	for i := range s.sweeps {
		if s.sweeps[i].ID == rec.ID {
			s.sweeps[i] = rec
			return
		}
	}
	s.sweeps = append(s.sweeps, rec)
	created := func(r core.SweepRecord) time.Time {
		t, _ := time.Parse(time.RFC3339Nano, r.CreatedAt)
		return t
	}
	sort.SliceStable(s.sweeps, func(i, j int) bool { return created(s.sweeps[i]).After(created(s.sweeps[j])) })
}

func (s *viewState) findSweepRecord(id string) (core.SweepRecord, bool) {
	for _, rec := range s.sweeps {
		if rec.ID == id {
			return rec, true
		}
	}
	return core.SweepRecord{}, false
}

func sweepShortID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func sweepDefaultPresetName(sweepID string) string {
	short := sweepShortID(sweepID)
	if short == "" {
		return "best-config"
	}
	return "best-" + short
}

func sweepNodeEqual(a, b string) bool {
	na := strings.TrimSpace(a)
	nb := strings.TrimSpace(b)
	if na == "" {
		na = core.LocalNodeID
	}
	if nb == "" {
		nb = core.LocalNodeID
	}
	return na == nb
}

// sweepPresetExists checks live persisted presets when service is attached so external writes are never overwritten silently.
func (s *viewState) sweepPresetExists(nodeID, model, engine, name string) bool {
	target := strings.TrimSpace(name)
	if target == "" {
		return false
	}
	presets := s.lookupServicePresets(model, engine)
	if s.service != nil && s.preview == nil {
		nid := cmp.Or(strings.TrimSpace(nodeID), core.LocalNodeID)
		presets = s.service.RecentNodeServices(nid)
	}
	for _, p := range presets {
		if p.Model == model && p.Engine == engine && strings.TrimSpace(p.PresetName) == target && sweepNodeEqual(p.NodeID, nodeID) {
			return true
		}
	}
	return false
}

// saveSweepItemAsPreset persists a completed sweep item as a named preset without overwriting the default preset.
func (s *viewState) saveSweepItemAsPreset(rec core.SweepRecord, it core.SweepItem, name string, overwriteConfirmed bool) (saved bool, needConfirm bool, errMsg string) {
	if it.Status != core.SweepItemDone {
		return false, false, l10n.TR("sweep.preset.err_not_done")
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false, false, l10n.TR("sweep.preset.err_empty")
	}
	cleanedExtra, cleanOK := core.SanitizeExtraArgs(it.Request.ExtraArgs)
	if !cleanOK || core.HasForbiddenStandaloneExtraArgs(cleanedExtra) {
		return false, false, l10n.TR("sweep.preset.err_forbidden_args")
	}
	nodeID := cmp.Or(strings.TrimSpace(rec.NodeID), core.LocalNodeID)
	preset := core.ServicePreset{
		NodeID:      nodeID,
		PresetName:  trimmed,
		Model:       it.Request.Model,
		Engine:      it.Request.Engine,
		ContextSize: it.Request.ContextSize,
		GPULayers:   cloneIntPtrUI(it.Request.GPULayers),
		Threads:     cloneIntPtrUI(it.Request.Threads),
		ExtraArgs:   append([]string(nil), cleanedExtra...),
	}
	if s.preview != nil {
		if s.sweepPresetExists(nodeID, it.Request.Model, it.Request.Engine, trimmed) && !overwriteConfirmed {
			return false, true, ""
		}
		if !s.simulate(previewSaveServicePreset{preset: preset}) {
			s.upsertRecentServiceLocal(preset)
		}
		s.enqueueStatusToast(l10n.TR("services.params.toast.saved"))
		return true, false, ""
	}
	if s.service == nil {
		if s.sweepPresetExists(nodeID, it.Request.Model, it.Request.Engine, trimmed) && !overwriteConfirmed {
			return false, true, ""
		}
		s.upsertRecentServiceLocal(preset)
		s.enqueueStatusToast(l10n.TR("services.params.toast.saved"))
		return true, false, ""
	}
	if err := s.service.SaveNodeServicePresetChecked(nodeID, preset, overwriteConfirmed); err != nil {
		var apiErr *core.ApiError
		if errors.As(err, &apiErr) && apiErr != nil {
			if apiErr.Code == "conflict" && apiErr.Details["reason"] == "preset_exists" {
				return false, true, ""
			}
			return false, false, cmp.Or(apiErr.Message, human(apiErr.Code))
		}
		return false, false, l10n.TR("services.params.toast.save_failed")
	}
	if sweepNodeEqual(nodeID, core.LocalNodeID) {
		s.recentServices = s.service.RecentServices()
	}
	s.bumpServiceSnapshotSeq()
	s.enqueueStatusToast(l10n.TR("services.params.toast.saved"))
	return true, false, ""
}

// cancelSweep invokes CancelSweep independently of s.work so it works even while StartSweep/ContinueSweep holds s.busy.
func (s *viewState) cancelSweep(id string) {
	if s.service == nil || id == "" {
		return
	}
	r := s.sweepResultUI()
	r.cancellingID = id
	wasContinuing := false
	if r.continuingID == id && r.continueCancel != nil {
		r.continueCancel()
		wasContinuing = true
	}
	run := func() {
		e := s.service.CancelSweep(id)
		if e != nil && e.Code == "not_found" && wasContinuing {
			e = nil
		}
		var latest core.SweepRecord
		var hasLatest bool
		if rec, loadErr := s.service.LoadSweep(id); loadErr == nil {
			latest, hasLatest = rec, true
		}
		s.updateView(func() {
			if r.cancellingID == id {
				r.cancellingID = ""
			}
			if hasLatest {
				s.upsertSweepRecord(latest)
			}
			if e != nil {
				s.failure = e
			} else {
				s.enqueueStatusToast(l10n.TR("sweep.toast.cancelling"))
			}
		})
	}
	if s.win == nil && s.updateWindow == nil {
		run()
		return
	}
	go func() {
		run()
		s.refresh(true)
	}()
}

func (s *viewState) continueSweep(id string, stopRunning bool) {
	if s.service == nil || id == "" || s.busy {
		return
	}
	r := s.sweepResultUI()
	var confirmed []string
	if stopRunning && r.continueConfirmID == id {
		confirmed = slices.Clone(r.continueConfirmServices)
		r.continueConfirmID = ""
		r.continueConfirmServices = nil
	}
	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	continueCtx, cancel := context.WithCancel(baseCtx)
	r.continuingID = id
	r.continueCancel = cancel
	s.work(func() (string, *core.ApiError) {
		defer func() {
			cancel()
			s.updateView(func() {
				if r.continuingID == id {
					r.continuingID = ""
					r.continueCancel = nil
				}
			})
		}()
		rec, e := s.service.ContinueSweep(continueCtx, id, stopRunning, confirmed...)
		if continueCtx.Err() != nil {
			return "", nil
		}
		if e != nil && e.Code == "conflict" && e.Details["reason"] == "sweep_services_running" {
			services, _ := e.Details["services"].([]string)
			s.updateView(func() {
				r.continueConfirmID = id
				r.continueConfirmServices = slices.Clone(services)
				s.openSweep(id)
			})
			return "", nil
		}
		if e == nil {
			s.updateView(func() {
				r.continueConfirmID = ""
				r.continueConfirmServices = nil
				s.upsertSweepRecord(rec)
				s.openSweep(rec.ID)
			})
			return l10n.TR("sweep.toast.continued"), nil
		}
		return "", e
	})
}

func sweepHardwareSummary(hw core.SweepHardware) string {
	var parts []string
	if obj, err := parseDeviceSnapshot(hw.Hardware); err == nil && len(obj) > 0 {
		if nested := obj.object("hardware"); len(nested) > 0 {
			obj = nested
		}
		if cpu := strings.TrimSpace(fmt.Sprint(obj["cpu_model"])); obj["cpu_model"] != nil && cpu != "" {
			parts = append(parts, cpu)
		}
		for _, item := range obj.object("gpu").list("devices") {
			g := deviceItem(item)
			name := ""
			if g["name"] != nil {
				name = strings.TrimSpace(fmt.Sprint(g["name"]))
			}
			vram := ""
			if b, ok := sweepDeviceBytes(g["memory_total_bytes"]); ok && b > 0 {
				vram = formatGiB(b) + " GiB"
			}
			switch {
			case name != "" && vram != "":
				parts = append(parts, fmt.Sprintf("%s (%s)", name, vram))
			case name != "":
				parts = append(parts, name)
			case vram != "":
				parts = append(parts, l10n.TRf("sweep.hw.vram", "gib", vram))
			}
		}
		if mem, ok := sweepDeviceBytes(obj["memory_total_bytes"]); ok && mem > 0 {
			parts = append(parts, l10n.TRf("sweep.hw.ram", "gib", formatGiB(mem)))
		}
		if obj.flag("apple_silicon") {
			parts = append(parts, l10n.TR("sweep.hw.apple_silicon"))
		}
	}
	if hw.OS != "" || hw.Arch != "" {
		parts = append(parts, strings.Trim(hw.OS+"/"+hw.Arch, "/"))
	}
	if v := strings.TrimSpace(hw.EngineVersion); v != "" {
		parts = append(parts, l10n.TRf("sweep.hw.engine_version", "version", v))
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

func sweepDeviceBytes(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case fmt.Stringer:
		var n int64
		if _, err := fmt.Sscan(v.String(), &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

func sweepProgressCounts(rec core.SweepRecord) (done, failed, excluded, skipped, active int) {
	for _, it := range rec.Items {
		switch it.Status {
		case core.SweepItemDone:
			done++
		case core.SweepItemFailed:
			failed++
		case core.SweepItemExcluded:
			excluded++
		case core.SweepItemSkipped:
			skipped++
		default:
			active++
		}
	}
	return
}

// sweepElapsedText includes final service teardown by taking the latest of rec.UpdatedAt and item FinishedAt.
func sweepElapsedText(rec core.SweepRecord, nowFn func() time.Time) string {
	start, err := time.Parse(time.RFC3339Nano, rec.CreatedAt)
	if err != nil {
		return "—"
	}
	var end time.Time
	if rec.State == core.SweepStateRunning {
		end = nowFn()
	} else {
		if t, err := time.Parse(time.RFC3339Nano, rec.UpdatedAt); err == nil {
			end = t
		}
		for _, it := range rec.Items {
			if t, err := time.Parse(time.RFC3339Nano, it.FinishedAt); err == nil && t.After(end) {
				end = t
			}
		}
	}
	if end.Before(start) || end.IsZero() {
		return "—"
	}
	return formatDuration(end.Sub(start))
}

func formatSweepPassRate(m *core.ReportCompareMetrics) string {
	if m == nil || (m.Passed == nil && m.Valid == nil) {
		return "—"
	}
	if m.QualityComplete != nil && *m.QualityComplete && m.Passed != nil && m.Valid != nil && *m.Valid > 0 {
		rate := float64(*m.Passed) * 100 / float64(*m.Valid)
		return fmt.Sprintf("%.1f%% (%d/%d)", rate, *m.Passed, *m.Valid)
	}
	return reportNumber(m.Passed) + " / " + reportNumber(m.Valid)
}

func sweepOutputThroughput(m *core.ReportCompareMetrics) *float64 {
	if m == nil {
		return nil
	}
	if m.OutputTokensPerSecond != nil {
		return m.OutputTokensPerSecond
	}
	return m.DecodeTokensPerSecond
}

func formatSweepOutputThroughput(m *core.ReportCompareMetrics) string {
	v := sweepOutputThroughput(m)
	if v == nil {
		return "—"
	}
	return reportDecimal(*v) + " tok/s"
}

func formatSweepPeakMemory(m *core.ReportCompareMetrics) string {
	if m == nil || m.PeakMemoryBytes == nil {
		return "—"
	}
	return fmt.Sprintf("%.2f GiB", *m.PeakMemoryBytes/(1<<30))
}
