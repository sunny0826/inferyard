package core

import (
	"cmp"
	"context"
	"log"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	SweepDefaultSpeedFloorTPS = 20
	sweepParamRound           = 2
	sweepStopTimeout          = 60 * time.Second
	sweepHardwareTimeout      = 2 * time.Minute
)

// SweepStartRequest starts a parameter grid (Base + Axes) or, with Combo set, the two-round engine × model funnel.
type SweepStartRequest struct {
	Base                  StandaloneStartRequest `json:"base"`
	Axes                  []SweepAxis            `json:"axes"`
	Combo                 *SweepComboRequest     `json:"combo,omitempty"`
	ReasoningMode         string                 `json:"reasoning_mode,omitempty"`
	SpeedFloorTPS         float64                `json:"speed_floor_tps"`
	StopRunningServices   bool                   `json:"stop_running_services"`
	ConfirmedStopServices []string               `json:"confirmed_stop_services,omitempty"`
}

// sweepClaim owns the queue lock from claim until the background run, or abort, closes done.
type sweepClaim struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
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

func serviceLabel(st EngineState) string {
	if st.ServiceID != "" {
		return st.ServiceID
	}
	return ServiceIDFor(cmp.Or(st.ModelName, filepath.Base(st.Model)), cmp.Or(st.EngineName, st.Executable, st.Family, st.Candidate))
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
		busy = append(busy, serviceLabel(s.engine.state))
	}
	for id := range s.preparingServices {
		busy = append(busy, id)
	}
	slices.Sort(busy)
	return slices.Compact(busy)
}

func hasUnconfirmedBusyServices(busy, confirmed []string) bool {
	for _, id := range busy {
		if !slices.Contains(confirmed, id) {
			return true
		}
	}
	return false
}

// claimSweep checks every precondition and takes the queue lock in one critical section.
func (s *Service) claimSweep(id string, stopRunning bool, confirmedStop ...string) (*sweepClaim, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closing:
		return nil, Err("service_closing")
	case s.activeSweep != "":
		return nil, Conflict("sweep_active")
	case s.runsActiveLocked():
		return nil, Err("run_active")
	case s.orphan != nil || len(s.orphanedServices) > 0:
		return nil, Err("engine_orphaned")
	}
	if busy := s.sweepBusyServicesLocked(); len(busy) > 0 && (!stopRunning || hasUnconfirmedBusyServices(busy, confirmedStop)) {
		e := Conflict("sweep_services_running")
		e.Details["services"] = busy
		return nil, e
	}
	ctx, cancel := context.WithCancel(s.ctx)
	c := &sweepClaim{id: id, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	s.activeSweep, s.sweepCancel, s.sweepDone, s.sweepUserCancelled = id, cancel, c.done, false
	return c, nil
}

func (s *Service) releaseSweep(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep == id {
		s.activeSweep, s.sweepCancel, s.sweepUserCancelled = "", nil, false
	}
}

func (s *Service) abortClaim(c *sweepClaim) {
	s.releaseSweep(c.id)
	c.cancel()
	close(c.done)
}

// prepareContext ends when either the caller or the claim is cancelled; call the returned stop when done.
func (c *sweepClaim) prepareContext(caller context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(c.ctx)
	unregister := context.AfterFunc(caller, cancel)
	return ctx, func() { unregister(); cancel() }
}

// clearNodeForSweep stops confirmed services and verifies the node is idle before the batch starts.
func (s *Service) clearNodeForSweep(ctx context.Context, sweepID string, stopRunning bool, confirmedStop []string) *ApiError {
	if stopRunning {
		s.mu.Lock()
		busy := s.sweepBusyServicesLocked()
		s.mu.Unlock()
		if hasUnconfirmedBusyServices(busy, confirmedStop) {
			e := Conflict("sweep_services_running")
			e.Details["services"] = busy
			return e
		}
		if apiErr := s.stopActiveServicesAndWait(ctx, sweepID); apiErr != nil {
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
	if raw = strings.TrimSpace(raw); raw == "" {
		return s.ReasoningMode(), nil
	}
	mode, ok := ParseReasoningMode(raw)
	if !ok {
		return "", Err("invalid_input")
	}
	return mode, nil
}

func sweepItemsFromPlan(plan SweepPlan) ([]SweepItem, *ApiError) {
	items, pending := make([]SweepItem, 0, len(plan.Items)), 0
	for _, item := range plan.Items {
		items = append(items, SweepItem{SweepPlanItem: item, Round: sweepParamRound})
		if item.Status == SweepItemPending {
			pending++
		}
	}
	if pending == 0 {
		return nil, Err("sweep_nothing_to_run")
	}
	return items, nil
}

// StartSweep validates first, then stops confirmed services, freezes hardware and plans memory on that snapshot.
func (s *Service) StartSweep(ctx context.Context, req SweepStartRequest) (SweepRecord, *ApiError) {
	if ctx.Err() != nil {
		return SweepRecord{}, Err("cancelled")
	}
	if math.IsNaN(req.SpeedFloorTPS) || math.IsInf(req.SpeedFloorTPS, 0) || req.SpeedFloorTPS < 0 {
		return SweepRecord{}, Err("invalid_input")
	}
	req = clone(req)
	if req.SpeedFloorTPS == 0 {
		req.SpeedFloorTPS = SweepDefaultSpeedFloorTPS
	}
	mode, apiErr := s.resolveSweepReasoning(req.ReasoningMode)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if _, _, apiErr := s.sweepsRootDir(); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	rec := SweepRecord{ID: uuid(), NodeID: LocalNodeID, State: SweepStateRunning, CreatedAt: now(), Base: req.Base, Axes: req.Axes,
		Bundle: SweepBundle, ReasoningMode: mode, SpeedFloorTPS: req.SpeedFloorTPS}
	prep, apiErr := s.sweepPrepFor(req, &rec)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	claim, apiErr := s.claimSweep(rec.ID, req.StopRunningServices, req.ConfirmedStopServices...)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	prepCtx, stopPrep := claim.prepareContext(ctx)
	defer stopPrep()
	out, apiErr := s.prepareSweep(prepCtx, claim, &rec, prep, req.StopRunningServices, req.ConfirmedStopServices)
	if apiErr != nil {
		s.abortClaim(claim)
		return SweepRecord{}, apiErr
	}
	if prepCtx.Err() != nil {
		for i := range rec.Items {
			if rec.Items[i].Status == SweepItemPending {
				rec.Items[i].Status = SweepItemSkipped
			}
		}
		s.dropPreparedSweep(claim, &rec, SweepStateCancelled)
		return SweepRecord{}, Err("cancelled")
	}
	s.launchSweep(claim, rec)
	return out, nil
}

// dropPreparedSweep records the final state of a saved batch that will not launch and releases the lock.
func (s *Service) dropPreparedSweep(claim *sweepClaim, rec *SweepRecord, state string) {
	rec.State = state
	s.persistSweep(rec)
	s.abortClaim(claim)
}

// prepareSweep tolerates a stale first snapshot, refuses before stopping anything when no combo fits, then replans post-stop.
func (s *Service) prepareSweep(ctx context.Context, claim *sweepClaim, rec *SweepRecord, prep sweepPrep, stopRunning bool, confirmedStop []string) (SweepRecord, *ApiError) {
	if _, _, apiErr := prep.plan(); apiErr != nil && apiErr.Code != "sweep_nothing_to_run" && apiErr.Code != "sweep_too_large" {
		return SweepRecord{}, apiErr
	}
	hwCtx, cancel := context.WithTimeout(ctx, 2*sweepHardwareTimeout)
	defer cancel()
	if _, apiErr := s.captureSweepHardware(hwCtx, prep.engines, time.Now()); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if _, _, apiErr := prep.plan(); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	stoppedAt := time.Now()
	if apiErr := s.clearNodeForSweep(ctx, claim.id, stopRunning, confirmedStop); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	var apiErr *ApiError
	if rec.Hardware, apiErr = s.captureSweepHardware(hwCtx, prep.engines, stoppedAt); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if rec.Family, rec.Items, apiErr = prep.plan(); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if rec.IsCombo() {
		rec.Base = rec.Items[0].Request
	}
	if ctx.Err() != nil {
		return SweepRecord{}, Err("cancelled")
	}
	if apiErr := s.saveSweep(rec); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	return clone(*rec), nil
}

// ContinueSweep resumes an interrupted batch, skipping finished items.
func (s *Service) ContinueSweep(ctx context.Context, id string, stopRunning bool, confirmedStop ...string) (SweepRecord, *ApiError) {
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
	target := s.sweepTargetFor()
	for _, it := range rec.Items {
		if ctx.Err() != nil {
			return SweepRecord{}, Err("cancelled")
		}
		if it.Status != SweepItemPending && it.Status != SweepItemRunning {
			continue
		}
		if it.Status == SweepItemRunning && it.RunPath != "" {
			if complete, err := target.RunComplete(it.RunPath); err == nil && complete {
				continue
			}
		}
		if apiErr := validateStandaloneStartRequest(it.Request); apiErr != nil {
			return SweepRecord{}, apiErr
		}
		if HasForbiddenStandaloneExtraArgs(it.Request.ExtraArgs) {
			return SweepRecord{}, Err("invalid_input")
		}
		if apiErr := target.PreflightItem(it.Request); apiErr != nil {
			return SweepRecord{}, apiErr
		}
	}
	if ctx.Err() != nil {
		return SweepRecord{}, Err("cancelled")
	}
	claim, apiErr := s.claimSweep(id, stopRunning, confirmedStop...)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	prepCtx, stopPrep := claim.prepareContext(ctx)
	defer stopPrep()
	if apiErr := s.clearNodeForSweep(prepCtx, id, stopRunning, confirmedStop); apiErr != nil {
		if apiErr.Code == "cancelled" || prepCtx.Err() != nil {
			s.cancelPreparedContinue(claim, &rec, ctx.Err() != nil, false)
			return SweepRecord{}, Err("cancelled")
		}
		s.abortClaim(claim)
		return SweepRecord{}, apiErr
	}
	if prepCtx.Err() != nil {
		s.cancelPreparedContinue(claim, &rec, ctx.Err() != nil, false)
		return SweepRecord{}, Err("cancelled")
	}
	rec.State = SweepStateRunning
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		s.abortClaim(claim)
		return SweepRecord{}, apiErr
	}
	if prepCtx.Err() != nil {
		s.cancelPreparedContinue(claim, &rec, ctx.Err() != nil, true)
		return SweepRecord{}, Err("cancelled")
	}
	out := clone(rec)
	s.launchSweep(claim, rec)
	return out, nil
}

func (s *Service) cancelPreparedContinue(claim *sweepClaim, rec *SweepRecord, callerCancelled, savedRunning bool) {
	if s.sweepCancelledByUser() || (callerCancelled && s.ctx.Err() == nil) {
		for i := range rec.Items {
			if it := &rec.Items[i]; it.Status == SweepItemPending || it.Status == SweepItemRunning {
				it.Status, it.FinishedAt = SweepItemSkipped, now()
			}
		}
		s.dropPreparedSweep(claim, rec, SweepStateCancelled)
		return
	}
	if savedRunning {
		s.dropPreparedSweep(claim, rec, SweepStateInterrupted)
		return
	}
	s.abortClaim(claim)
}

// CancelSweep stops the active batch, including one still preparing.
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

func (s *Service) launchSweep(c *sweepClaim, rec SweepRecord) {
	go func() {
		defer close(c.done)
		defer c.cancel()
		defer s.releaseSweep(rec.ID)
		s.runSweep(c.ctx, &rec)
	}()
}

// waitSweepDone blocks shutdown until the batch, preparing or running, has stopped its own service.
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

// runSweep runs items in order; once every item is settled, a combo batch appends its round-2 grid and keeps going.
func (s *Service) runSweep(ctx context.Context, rec *SweepRecord) {
	target := s.sweepTargetFor()
	for i := 0; ; i++ {
		if ctx.Err() != nil {
			s.finishCancelledSweep(rec, i)
			return
		}
		if i == len(rec.Items) && !s.promoteSweep(target, rec) {
			break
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
	completeSweep(rec)
	s.persistSweep(rec)
}

func completeSweep(rec *SweepRecord) {
	rec.State = SweepStateCompleted
	r := RecommendSweep(rec.Items, rec.SpeedFloorTPS)
	rec.Recommendation = &r
}

// hasOpenSweepItems also counts a combo batch whose round-2 promotion has not been decided yet.
func hasOpenSweepItems(rec *SweepRecord) bool {
	if rec.IsCombo() && rec.Combo.PromotedAt == "" {
		return true
	}
	for _, it := range rec.Items {
		if it.Status == SweepItemPending || it.Status == SweepItemRunning {
			return true
		}
	}
	return false
}

// finishCancelledSweep skips the rest on user cancel; on shutdown it keeps "running" so reopen shows interrupted.
func (s *Service) finishCancelledSweep(rec *SweepRecord, from int) {
	if !s.sweepCancelledByUser() {
		if !hasOpenSweepItems(rec) {
			completeSweep(rec)
		}
		log.Printf("sweep %s: stopped by shutdown in state %s", rec.ID, rec.State)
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
