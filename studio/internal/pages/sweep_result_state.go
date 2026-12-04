package pages

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type sweepResultState struct {
	openedID                string
	returnToHistory         bool
	returnToReports         bool
	returnReportsTab        int
	returnReportRef         string
	returnReportRun         int
	loadError               *core.ApiError
	table, table2           pageTableState
	staleIDs                map[string]bool
	expandedCmd             map[int]bool
	expandedLog             map[int]bool
	dismissedAutoExpand     map[sweepTableKind]bool
	recommendCmdExpanded    bool
	revealItemIndex         int
	saveItemIndex           int
	saveInputFocus          ui.Handle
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
			expandedCmd:     map[int]bool{},
			expandedLog:     map[int]bool{},
			revealItemIndex: -1,
			saveItemIndex:   -1,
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
		r.returnToHistory = false
		r.returnToReports = false
		r.returnReportsTab = 0
		r.returnReportRef = ""
		r.returnReportRun = 0
		r.loadError = nil
		r.table, r.table2 = pageTableState{}, pageTableState{}
		r.expandedCmd = map[int]bool{}
		r.expandedLog = map[int]bool{}
		r.dismissedAutoExpand = nil
		r.recommendCmdExpanded = false
		r.revealItemIndex = -1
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
		_, wasCached := s.findSweepRecord(id)
		if rec, apiErr := s.service.LoadSweep(id); apiErr == nil {
			r.loadError = nil
			if r.staleIDs == nil {
				r.staleIDs = map[string]bool{}
			}
			r.staleIDs[id] = rec.State != core.SweepStateRunning && s.service.SweepHardwareStale(rec)
			s.upsertSweepRecord(rec)
		} else {
			r.loadError = apiErr
			s.removeSweepRecord(id)
			if wasCached || (apiErr != nil && apiErr.Code != "not_found") {
				s.sweepsPartial = true
			}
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

func (s *viewState) openSweepFromReports(sweepID, returnReportRef string) {
	id := strings.TrimSpace(sweepID)
	if id == "" {
		return
	}
	if s.openedReport != nil && strings.TrimSpace(returnReportRef) != "" && s.reportReturnSweepID == id {
		s.reportReturnSweepID = ""
		s.closeOpenedReport()
		s.openSweep(id)
		return
	}
	prevTab := s.reportsTab
	prevRun := 0
	if s.openedReport != nil && s.openedReport.reference == strings.TrimSpace(returnReportRef) {
		prevRun = s.openedReport.run
	}
	s.reportDialogOpen = false
	s.nodes.compareOpen = false
	s.nodes.comparePickerOpen = false
	s.historyDetailPath = ""
	s.reportReturnSweepID = ""
	s.closeOpenedReport()
	s.openSweep(id)
	r := s.sweepResultUI()
	r.returnToHistory = false
	r.returnToReports = true
	r.returnReportsTab = prevTab
	r.returnReportRef = strings.TrimSpace(returnReportRef)
	r.returnReportRun = prevRun
}

func (s *viewState) closeSweep() {
	if s.sweepResult == nil {
		return
	}
	returnToReports := s.sweepResult.returnToReports
	returnReportsTab := s.sweepResult.returnReportsTab
	returnReportRef := s.sweepResult.returnReportRef
	returnReportRun := s.sweepResult.returnReportRun
	if s.sweepResult.returnToHistory {
		s.benchmarksTab = benchmarksTabHistory
	}
	s.sweepResult.returnToHistory = false
	s.sweepResult.returnToReports = false
	s.sweepResult.returnReportsTab = 0
	s.sweepResult.returnReportRef = ""
	s.sweepResult.returnReportRun = 0
	s.sweepResult.openedID = ""
	s.sweepResult.loadError = nil
	s.sweepResult.saveItemIndex = -1
	s.sweepResult.saveConfirmOverwrite = false
	s.sweepResult.saveError = ""
	s.historyDetailPath = ""
	if returnToReports {
		s.reportsTab = returnReportsTab
		if returnReportRef != "" {
			s.openReportAtRun(returnReportRef, returnReportRun)
		} else {
			s.selected = "reports"
		}
	}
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
	nodeID := cmp.Or(strings.TrimSpace(rec.NodeID), core.LocalNodeID)
	cleanedExtra, cleanOK := core.SanitizeExtraArgs(it.Request.ExtraArgs)
	forbiddenExtra := core.HasForbiddenStandaloneExtraArgs(cleanedExtra)
	if !sweepNodeEqual(nodeID, core.LocalNodeID) {
		forbiddenExtra = core.HasForbiddenRemoteExtraArgs(cleanedExtra)
	}
	if !cleanOK || forbiddenExtra {
		return false, false, l10n.TR("sweep.preset.err_forbidden_args")
	}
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
	} else {
		if s.nodes.recentServices == nil {
			s.nodes.recentServices = map[string][]core.ServicePreset{}
		}
		s.nodes.recentServices[nodeID] = s.service.RecentNodeServices(nodeID)
	}
	s.bumpServiceSnapshotSeq()
	s.enqueueStatusToast(l10n.TR("services.params.toast.saved"))
	return true, false, ""
}

// cancelSweep invokes CancelSweep independently of s.work so it works even while StartSweep/ContinueSweep holds s.busy.
func (s *viewState) cancelSweep(id string) {
	if id == "" {
		return
	}
	if s.preview != nil {
		if rec, ok := s.findSweepRecord(id); ok {
			rec.State = core.SweepStateCancelled
			for i := range rec.Items {
				if rec.Items[i].Status == core.SweepItemPending || rec.Items[i].Status == core.SweepItemRunning {
					rec.Items[i].Status = core.SweepItemSkipped
				}
			}
			s.upsertSweepRecord(rec)
			s.enqueueStatusToast(l10n.TR("sweep.toast.cancelling"))
		}
		return
	}
	if s.service == nil {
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
	if id == "" || s.busy {
		return
	}
	if s.preview != nil {
		if rec, ok := s.findSweepRecord(id); ok && rec.State == core.SweepStateInterrupted {
			rec.State = core.SweepStateRunning
			for i := range rec.Items {
				if rec.Items[i].Status == core.SweepItemPending {
					rec.Items[i].Status = core.SweepItemRunning
					break
				}
			}
			r := s.sweepResultUI()
			r.continueConfirmID = ""
			r.continueConfirmServices = nil
			s.upsertSweepRecord(rec)
			s.openSweep(rec.ID)
			s.enqueueStatusToast(l10n.TR("sweep.toast.continued"))
		}
		return
	}
	if s.service == nil {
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
