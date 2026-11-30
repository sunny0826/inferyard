package pages

import (
	"cmp"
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
	expandedCmd             map[int]bool
	expandedLog             map[int]bool
	saveItemIndex           int
	saveNameDraft           string
	saveConfirmOverwrite    bool
	saveError               string
	continueConfirmID       string
	continueConfirmServices []string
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
			s.upsertSweepRecord(rec)
		}
	}
}

func (s *viewState) closeSweep() {
	if s.sweepResult == nil {
		return
	}
	s.sweepResult.openedID = ""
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

func (s *viewState) sweepPresetExists(nodeID, model, engine, name string) bool {
	target := strings.TrimSpace(name)
	if target == "" {
		return false
	}
	for _, p := range s.lookupServicePresets(model, engine) {
		if strings.TrimSpace(p.PresetName) == target && sweepNodeEqual(p.NodeID, nodeID) {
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
	nodeID := cmp.Or(strings.TrimSpace(rec.NodeID), core.LocalNodeID)
	if s.sweepPresetExists(nodeID, it.Request.Model, it.Request.Engine, trimmed) && !overwriteConfirmed {
		return false, true, ""
	}
	preset := core.ServicePreset{
		NodeID:      nodeID,
		PresetName:  trimmed,
		Model:       it.Request.Model,
		Engine:      it.Request.Engine,
		ContextSize: it.Request.ContextSize,
		GPULayers:   cloneIntPtrUI(it.Request.GPULayers),
		Threads:     cloneIntPtrUI(it.Request.Threads),
		ExtraArgs:   append([]string(nil), it.Request.ExtraArgs...),
	}
	if s.preview != nil {
		if !s.simulate(previewSaveServicePreset{preset: preset}) {
			s.upsertRecentServiceLocal(preset)
		}
		s.enqueueStatusToast(l10n.TR("services.params.toast.saved"))
		return true, false, ""
	}
	if s.service == nil {
		s.upsertRecentServiceLocal(preset)
		s.enqueueStatusToast(l10n.TR("services.params.toast.saved"))
		return true, false, ""
	}
	if err := s.service.SaveNodeServicePreset(nodeID, preset); err != nil {
		var apiErr *core.ApiError
		if errors.As(err, &apiErr) && apiErr != nil {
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

func (s *viewState) cancelSweep(id string) {
	if s.service == nil || id == "" {
		return
	}
	r := s.sweepResultUI()
	r.cancellingID = id
	s.work(func() (string, *core.ApiError) {
		e := s.service.CancelSweep(id)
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
		})
		if e != nil {
			return "", e
		}
		return l10n.TR("sweep.toast.cancelling"), nil
	})
}

func (s *viewState) continueSweep(id string, stopRunning bool) {
	if s.service == nil || id == "" {
		return
	}
	r := s.sweepResultUI()
	var confirmed []string
	if stopRunning && r.continueConfirmID == id {
		confirmed = slices.Clone(r.continueConfirmServices)
	}
	ctx := s.ctx
	s.work(func() (string, *core.ApiError) {
		rec, e := s.service.ContinueSweep(ctx, id, stopRunning, confirmed...)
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
		if gpus := obj.object("gpu").list("devices"); len(gpus) > 0 {
			g := deviceItem(gpus[0])
			name := ""
			if g["name"] != nil {
				name = strings.TrimSpace(fmt.Sprint(g["name"]))
			}
			vram := ""
			if b, ok := sweepDeviceBytes(g["memory_total_bytes"]); ok && b > 0 {
				vram = formatGiB(b) + " GB"
			}
			switch {
			case name != "" && vram != "":
				parts = append(parts, fmt.Sprintf("%s (%s)", name, vram))
			case name != "":
				parts = append(parts, name)
			case vram != "":
				parts = append(parts, "VRAM "+vram)
			}
		}
		if mem, ok := sweepDeviceBytes(obj["memory_total_bytes"]); ok && mem > 0 {
			parts = append(parts, l10n.TRf("sweep.hw.ram", "gb", formatGiB(mem)))
		}
		if obj.flag("apple_silicon") {
			parts = append(parts, "Apple Silicon")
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

func sweepElapsedText(rec core.SweepRecord, nowFn func() time.Time) string {
	start, err := time.Parse(time.RFC3339Nano, rec.CreatedAt)
	if err != nil {
		return "—"
	}
	var end time.Time
	if rec.State == core.SweepStateRunning {
		end = nowFn()
	} else {
		for _, it := range rec.Items {
			if t, err := time.Parse(time.RFC3339Nano, it.FinishedAt); err == nil && t.After(end) {
				end = t
			}
		}
		if end.IsZero() {
			end, _ = time.Parse(time.RFC3339Nano, rec.UpdatedAt)
		}
	}
	if end.Before(start) || end.IsZero() {
		return "—"
	}
	return formatDuration(end.Sub(start))
}

func formatSweepPassRate(m *core.ReportCompareMetrics) string {
	if m == nil || m.Passed == nil || m.Valid == nil || *m.Valid <= 0 {
		return "—"
	}
	rate := float64(*m.Passed) / float64(*m.Valid) * 100
	return fmt.Sprintf("%d/%d (%.1f%%)", *m.Passed, *m.Valid, rate)
}

func formatSweepDecodeSpeed(m *core.ReportCompareMetrics) string {
	if m == nil || m.DecodeTokensPerSecond == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f tok/s", *m.DecodeTokensPerSecond)
}

func formatSweepPeakMemory(m *core.ReportCompareMetrics) string {
	if m == nil || m.PeakMemoryBytes == nil || *m.PeakMemoryBytes <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f GB", *m.PeakMemoryBytes/(1<<30))
}
