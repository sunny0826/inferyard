package core

import (
	"context"
	"log"
	"strings"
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

// sweepBusyServicesLocked lists services that would share the node with a sweep.
func (s *Service) sweepBusyServicesLocked() []string {
	var busy []string
	for id, e := range s.services {
		if e != nil && isActiveServiceState(e.state.State) {
			busy = append(busy, id)
		}
	}
	if s.engine != nil && isActiveServiceState(s.engine.state.State) {
		busy = append(busy, s.engine.state.ServiceID)
	}
	for id := range s.preparingServices {
		busy = append(busy, id)
	}
	return busy
}

// claimSweep checks every precondition and takes the queue lock in one critical section.
func (s *Service) claimSweep(id string, stopRunning bool) *ApiError {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closing:
		return Err("service_closing")
	case s.activeSweep != "":
		return Conflict("sweep_active")
	case s.runsActiveLocked():
		return Err("run_active")
	case s.orphan != nil || len(s.orphanedServices) > 0:
		return Err("engine_orphaned")
	}
	if busy := s.sweepBusyServicesLocked(); len(busy) > 0 && !stopRunning {
		e := Conflict("sweep_services_running")
		e.Details["services"] = busy
		return e
	}
	s.activeSweep, s.sweepUserCancelled = id, false
	return nil
}

func (s *Service) releaseSweep(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep == id {
		s.activeSweep, s.sweepCancel, s.sweepUserCancelled = "", nil, false
	}
}

// clearNodeForSweep stops confirmed services and verifies the node is idle before the batch starts.
func (s *Service) clearNodeForSweep(ctx context.Context, stopRunning bool) *ApiError {
	if stopRunning {
		if apiErr := s.StopActiveServicesAndWait(ctx); apiErr != nil {
			return apiErr
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if busy := s.sweepBusyServicesLocked(); len(busy) > 0 {
		e := Conflict("sweep_services_running")
		e.Details["services"] = busy
		return e
	}
	return nil
}

func (s *Service) resolveSweepReasoning(raw string) (string, *ApiError) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = strings.TrimSpace(s.userSettings().ReasoningMode)
	}
	if raw == "" {
		return "", nil
	}
	mode, ok := ParseReasoningMode(raw)
	if !ok {
		return "", Err("invalid_input")
	}
	return mode, nil
}

// StartSweep freezes hardware, plans the grid on that snapshot and runs the batch in the background.
func (s *Service) StartSweep(ctx context.Context, req SweepStartRequest) (SweepRecord, *ApiError) {
	if ctx.Err() != nil {
		return SweepRecord{}, Err("cancelled")
	}
	if req.SpeedFloorTPS <= 0 {
		req.SpeedFloorTPS = SweepDefaultSpeedFloorTPS
	}
	mode, apiErr := s.resolveSweepReasoning(req.ReasoningMode)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	rec := SweepRecord{ID: uuid(), NodeID: LocalNodeID, State: SweepStateRunning, CreatedAt: now(), Base: req.Base, Axes: req.Axes,
		Bundle: SweepBundle, ReasoningMode: mode, SpeedFloorTPS: req.SpeedFloorTPS}
	if apiErr := s.claimSweep(rec.ID, req.StopRunningServices); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	launched := false
	defer func() {
		if !launched {
			s.releaseSweep(rec.ID)
		}
	}()
	hwCtx, cancel := context.WithTimeout(ctx, sweepHardwareTimeout)
	defer cancel()
	if rec.Hardware, apiErr = s.captureSweepHardware(hwCtx, req.Base.Engine); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if apiErr := s.clearNodeForSweep(ctx, req.StopRunningServices); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	plan, apiErr := s.PlanSweep(SweepPlanRequest{Base: req.Base, Axes: req.Axes})
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	rec.Family = plan.Family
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
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	launched = true
	out := clone(rec)
	s.launchSweep(rec)
	return out, nil
}

// ContinueSweep resumes an interrupted batch, skipping finished items.
func (s *Service) ContinueSweep(ctx context.Context, id string, stopRunning bool) (SweepRecord, *ApiError) {
	if ctx.Err() != nil {
		return SweepRecord{}, Err("cancelled")
	}
	rec, apiErr := s.LoadSweep(id)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if rec.State != SweepStateInterrupted {
		return SweepRecord{}, Conflict("sweep_not_interrupted")
	}
	if apiErr := s.claimSweep(id, stopRunning); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if apiErr := s.clearNodeForSweep(ctx, stopRunning); apiErr != nil {
		s.releaseSweep(id)
		return SweepRecord{}, apiErr
	}
	rec.State = SweepStateRunning
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		s.releaseSweep(id)
		return SweepRecord{}, apiErr
	}
	out := clone(rec)
	s.launchSweep(rec)
	return out, nil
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

// waitSweepDone blocks shutdown until the batch has stopped its own service.
func (s *Service) waitSweepDone() {
	s.mu.Lock()
	done := s.sweepDone
	s.mu.Unlock()
	if done != nil {
		<-done
	}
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
		if ctx.Err() != nil {
			s.finishCancelledSweep(rec, i)
			return
		}
		switch rec.Items[i].Status {
		case SweepItemPending, SweepItemRunning:
		default:
			continue
		}
		switch s.runSweepItem(ctx, target, rec, i) {
		case sweepItemAbort:
			rec.State = SweepStateInterrupted
			s.persistSweep(rec)
			return
		case sweepItemCancelled:
			s.finishCancelledSweep(rec, i)
			return
		}
	}
	rec.State = SweepStateCompleted
	s.persistSweep(rec)
}

// finishCancelledSweep skips the rest on user cancel; on shutdown it keeps "running" so reopen shows interrupted.
func (s *Service) finishCancelledSweep(rec *SweepRecord, from int) {
	if !s.sweepCancelledByUser() {
		log.Printf("sweep %s: interrupted by shutdown", rec.ID)
		s.persistSweep(rec)
		return
	}
	for j := from; j < len(rec.Items); j++ {
		if it := &rec.Items[j]; it.Status == SweepItemPending || it.Status == SweepItemRunning {
			it.Status, it.FinishedAt = SweepItemSkipped, now()
		}
	}
	rec.State = SweepStateCancelled
	s.persistSweep(rec)
}
