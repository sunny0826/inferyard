package core

import (
	"context"
	"log"
	"time"
)

const (
	SweepDefaultSpeedFloorTPS = 20
	sweepParamRound           = 2
	sweepStopTimeout          = 60 * time.Second
	sweepHardwareTimeout      = 2 * time.Minute
)

type SweepStartRequest struct {
	Base                StandaloneStartRequest `json:"base"`
	Axes                []SweepAxis            `json:"axes"`
	ReasoningMode       string                 `json:"reasoning_mode,omitempty"`
	SpeedFloorTPS       float64                `json:"speed_floor_tps"`
	StopRunningServices bool                   `json:"stop_running_services"`
}

type sweepItemOutcome int

const (
	sweepItemNext sweepItemOutcome = iota
	sweepItemCancelled
	sweepItemAbort
)

func (s *Service) sweepTargetFor() sweepTarget {
	if s.sweepTarget != nil {
		return s.sweepTarget
	}
	return localSweepTarget{s: s}
}

// ActiveSweepID returns the batch currently holding the benchmark queue, if any.
func (s *Service) ActiveSweepID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeSweep
}

// sweepPreflight refuses to start while another sweep or run is active, and lists running services.
func (s *Service) sweepPreflight(stopRunning bool) *ApiError {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep != "" {
		return Conflict("sweep_active")
	}
	if s.runsActiveLocked() {
		return Err("run_active")
	}
	var running []string
	for _, st := range s.managedServicesLocked() {
		if isActiveServiceState(st.State) {
			running = append(running, st.ServiceID)
		}
	}
	if len(running) > 0 && !stopRunning {
		e := Conflict("sweep_services_running")
		e.Details["services"] = running
		return e
	}
	return nil
}

func (s *Service) claimSweep(id string) *ApiError {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep != "" {
		return Conflict("sweep_active")
	}
	s.activeSweep = id
	return nil
}

func (s *Service) releaseSweep(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep == id {
		s.activeSweep, s.sweepCancel, s.sweepUserCancelled = "", nil, false
	}
}

// StartSweep plans the grid, freezes hardware and runs the batch in the background.
func (s *Service) StartSweep(ctx context.Context, req SweepStartRequest) (SweepRecord, *ApiError) {
	if req.SpeedFloorTPS <= 0 {
		req.SpeedFloorTPS = SweepDefaultSpeedFloorTPS
	}
	if apiErr := s.sweepPreflight(req.StopRunningServices); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	plan, apiErr := s.PlanSweep(SweepPlanRequest{Base: req.Base, Axes: req.Axes})
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	rec := SweepRecord{ID: uuid(), State: SweepStateRunning, CreatedAt: now(), Family: plan.Family, Base: req.Base, Axes: req.Axes,
		Bundle: SweepBundle, ReasoningMode: req.ReasoningMode, SpeedFloorTPS: req.SpeedFloorTPS}
	pending := 0
	for _, item := range plan.Items {
		rec.Items = append(rec.Items, SweepItem{SweepPlanItem: item, Round: sweepParamRound})
		if item.Status == SweepItemPending {
			pending++
		}
	}
	if pending == 0 {
		return SweepRecord{}, Err("sweep_nothing_to_run")
	}
	hwCtx, cancel := context.WithTimeout(ctx, sweepHardwareTimeout)
	defer cancel()
	if rec.Hardware, apiErr = s.captureSweepHardware(hwCtx, req.Base.Engine); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if apiErr := s.claimSweep(rec.ID); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if req.StopRunningServices {
		if apiErr := s.StopActiveServicesAndWait(ctx); apiErr != nil {
			s.releaseSweep(rec.ID)
			return SweepRecord{}, apiErr
		}
	}
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		s.releaseSweep(rec.ID)
		return SweepRecord{}, apiErr
	}
	s.launchSweep(rec)
	return rec, nil
}

// ContinueSweep resumes an interrupted batch, skipping finished items.
func (s *Service) ContinueSweep(ctx context.Context, id string, stopRunning bool) (SweepRecord, *ApiError) {
	if apiErr := s.sweepPreflight(stopRunning); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	rec, apiErr := s.LoadSweep(id)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if rec.State != SweepStateInterrupted {
		return SweepRecord{}, Conflict("sweep_not_interrupted")
	}
	if apiErr := s.claimSweep(id); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if stopRunning {
		if apiErr := s.StopActiveServicesAndWait(ctx); apiErr != nil {
			s.releaseSweep(id)
			return SweepRecord{}, apiErr
		}
	}
	rec.State = SweepStateRunning
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		s.releaseSweep(id)
		return SweepRecord{}, apiErr
	}
	s.launchSweep(rec)
	return rec, nil
}

// CancelSweep stops the active batch; the current item's service is stopped before it exits.
func (s *Service) CancelSweep(id string) *ApiError {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep != id || s.sweepCancel == nil {
		return Err("not_found")
	}
	s.sweepUserCancelled = true
	s.sweepCancel()
	return nil
}

func (s *Service) launchSweep(rec SweepRecord) {
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.mu.Lock()
	s.sweepCancel, s.sweepDone = cancel, done
	s.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		defer s.releaseSweep(rec.ID)
		s.runSweep(ctx, &rec)
	}()
}

func (s *Service) persistSweep(rec *SweepRecord) bool {
	if apiErr := s.saveSweep(rec); apiErr != nil {
		log.Printf("sweep %s: save failed: %s", rec.ID, apiErr.Code)
		return false
	}
	_ = s.Bus.Publish("sweep.updated", map[string]any{"id": rec.ID, "state": rec.State})
	return true
}

func (s *Service) sweepCancelledByUser() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepUserCancelled
}

func (s *Service) runSweep(ctx context.Context, rec *SweepRecord) {
	target := s.sweepTargetFor()
	for i := range rec.Items {
		switch rec.Items[i].Status {
		case SweepItemPending, SweepItemRunning:
		default:
			continue
		}
		switch s.runSweepItem(ctx, target, rec, i) {
		case sweepItemNext:
			continue
		case sweepItemAbort:
			rec.State = SweepStateInterrupted
			s.persistSweep(rec)
			return
		case sweepItemCancelled:
			if !s.sweepCancelledByUser() {
				log.Printf("sweep %s: interrupted by shutdown", rec.ID)
				return
			}
			for j := i; j < len(rec.Items); j++ {
				if it := &rec.Items[j]; it.Status == SweepItemPending || it.Status == SweepItemRunning {
					it.Status, it.FinishedAt = SweepItemSkipped, now()
				}
			}
			rec.State = SweepStateCancelled
			s.persistSweep(rec)
			return
		}
	}
	rec.State = SweepStateCompleted
	s.persistSweep(rec)
}

func failSweepItem(it *SweepItem, apiErr *ApiError) {
	it.Status, it.Error, it.FinishedAt = SweepItemFailed, apiErr, now()
}

func (s *Service) runSweepItem(ctx context.Context, t sweepTarget, rec *SweepRecord, i int) (outcome sweepItemOutcome) {
	it := &rec.Items[i]
	resumePath := ""
	if it.Status == SweepItemRunning {
		resumePath = it.RunPath
	}
	it.Status, it.Error, it.LogTail, it.Round = SweepItemRunning, nil, nil, sweepParamRound
	if it.StartedAt == "" {
		it.StartedAt = now()
	}
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	svc, command, apiErr := t.StartService(ctx, rec.ID, it.Request)
	if ctx.Err() != nil {
		if svc.ServiceID != "" {
			s.stopSweepService(t, rec, it, svc.ServiceID)
		}
		return sweepItemCancelled
	}
	if apiErr != nil {
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	it.Command, it.ServiceID = command, svc.ServiceID
	defer func() {
		if !s.stopSweepService(t, rec, it, svc.ServiceID) && outcome == sweepItemNext {
			outcome = sweepItemAbort
		}
	}()
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	ready, apiErr := t.WaitReady(ctx, svc.ServiceID)
	if ctx.Err() != nil {
		return sweepItemCancelled
	}
	if apiErr != nil {
		it.LogTail = t.LogTail(svc.ServiceID)
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	taskID, apiErr := s.startSweepRun(ctx, t, rec, ready, it, resumePath)
	if apiErr != nil {
		if ctx.Err() != nil {
			return sweepItemCancelled
		}
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	it.TaskID = taskID
	if !s.persistSweep(rec) {
		t.CancelRun(taskID)
		return sweepItemAbort
	}
	task, ok := s.waitSweepRun(ctx, t, rec, it)
	if !ok {
		return sweepItemCancelled
	}
	if task.State != "done" || task.Error != nil || task.Exit == nil || task.Exit.ExitCode != 0 || str(task.Exit.Completeness) != "complete" || it.RunPath == "" {
		failure := task.Error
		if failure == nil {
			failure = Err("run_incomplete")
		}
		it.LogTail = t.LogTail(svc.ServiceID)
		failSweepItem(it, failure)
		return s.persistOutcome(rec, sweepItemNext)
	}
	it.RunID, it.Exclusivity = str(task.RunId), task.Exclusivity
	reportPath, metrics, apiErr := t.Report(it.RunPath)
	it.ReportPath = reportPath
	if apiErr != nil {
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	it.Metrics, it.Status, it.FinishedAt = &metrics, SweepItemDone, now()
	return s.persistOutcome(rec, sweepItemNext)
}

func (s *Service) persistOutcome(rec *SweepRecord, outcome sweepItemOutcome) sweepItemOutcome {
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	return outcome
}

func (s *Service) startSweepRun(ctx context.Context, t sweepTarget, rec *SweepRecord, svc EngineState, it *SweepItem, resumePath string) (string, *ApiError) {
	if resumePath != "" {
		taskID, apiErr := t.ResumeRun(rec.ID, svc, resumePath)
		if apiErr == nil {
			return taskID, nil
		}
		if apiErr.Code != "not_found" && !(apiErr.Code == "conflict" && apiErr.Details["reason"] == "not_resumable") {
			return "", apiErr
		}
		log.Printf("sweep %s: item %d not resumable (%s), rerunning", rec.ID, it.Index, apiErr.Code)
		it.RunPath = ""
	}
	return t.StartRun(ctx, rec.ID, svc, it.Request, rec.ReasoningMode)
}

// waitSweepRun polls to a terminal task; on cancellation it cancels the run and reports false.
func (s *Service) waitSweepRun(ctx context.Context, t sweepTarget, rec *SweepRecord, it *SweepItem) (RunTask, bool) {
	for {
		task, ok := t.RunTask(it.TaskID)
		if !ok {
			return RunTask{State: "failed", Error: Err("run_incomplete")}, true
		}
		if path := str(task.RunPath); path != "" && path != it.RunPath {
			it.RunPath = path
			s.persistSweep(rec)
		}
		if terminal(task.State) {
			return task, true
		}
		select {
		case <-ctx.Done():
			t.CancelRun(it.TaskID)
			s.awaitSweepRunTerminal(t, it.TaskID)
			return task, false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Service) awaitSweepRunTerminal(t sweepTarget, taskID string) {
	deadline := time.Now().Add(sweepStopTimeout)
	for time.Now().Before(deadline) {
		if task, ok := t.RunTask(taskID); !ok || terminal(task.State) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	log.Printf("sweep: run %s did not stop within %s", taskID, sweepStopTimeout)
}

// stopSweepService stops the item's service and records a failure when the process does not exit.
func (s *Service) stopSweepService(t sweepTarget, rec *SweepRecord, it *SweepItem, serviceID string) bool {
	stopCtx, cancel := context.WithTimeout(context.Background(), sweepStopTimeout)
	defer cancel()
	apiErr := t.StopService(stopCtx, serviceID)
	if apiErr == nil || apiErr.Code == "not_found" {
		return true
	}
	log.Printf("sweep %s: stop %s failed: %s", rec.ID, serviceID, apiErr.Code)
	if it.Status != SweepItemFailed {
		failSweepItem(it, apiErr)
	}
	s.persistSweep(rec)
	return false
}
