package core

import (
	"cmp"
	"context"
	"log"
	"math"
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
	NodeID                string                 `json:"node_id,omitempty"`
	ReasoningMode         string                 `json:"reasoning_mode,omitempty"`
	SpeedFloorTPS         float64                `json:"speed_floor_tps"`
	StopRunningServices   bool                   `json:"stop_running_services"`
	ConfirmedStopServices []string               `json:"confirmed_stop_services,omitempty"`
}

func (s *Service) sweepTargetFor(nodeID string) sweepTarget {
	if s.sweepTarget != nil {
		return s.sweepTarget
	}
	if isLocalNode(nodeID) {
		return localSweepTarget{s: s}
	}
	return remoteSweepTarget{s: s, nodeID: nodeID}
}

// ActiveSweepID returns the batch currently holding the benchmark queue, if any.
func (s *Service) ActiveSweepID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeSweep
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
	nodeID := cmp.Or(strings.TrimSpace(req.NodeID), LocalNodeID)
	if !isLocalNode(nodeID) {
		if _, apiErr := s.onlineNode(nodeID); apiErr != nil {
			return SweepRecord{}, apiErr
		}
	}
	rec := SweepRecord{ID: uuid(), NodeID: nodeID, State: SweepStateRunning, CreatedAt: now(), Base: req.Base, Axes: req.Axes,
		Bundle: SweepBundle, ReasoningMode: mode, SpeedFloorTPS: req.SpeedFloorTPS}
	prep, apiErr := s.sweepPrepFor(req, &rec)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	claim, apiErr := s.claimSweepOn(rec.ID, nodeID, req.StopRunningServices, req.ConfirmedStopServices...)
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
	_, _, firstPlanErr := prep.plan()
	if firstPlanErr != nil && firstPlanErr.Code != "sweep_nothing_to_run" && firstPlanErr.Code != "sweep_too_large" {
		return SweepRecord{}, firstPlanErr
	}
	hwCtx, cancel := context.WithTimeout(ctx, 2*sweepHardwareTimeout)
	defer cancel()
	var firstHW SweepHardware
	var apiErr *ApiError
	if firstPlanErr == nil {
		firstHW, apiErr = s.captureSweepHardwareRecentOn(hwCtx, rec.NodeID, prep.engines)
	} else {
		firstHW, apiErr = s.captureSweepHardwareOn(hwCtx, rec.NodeID, prep.engines, time.Now())
	}
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if _, _, apiErr := prep.plan(); apiErr != nil {
		return SweepRecord{}, apiErr
	}
	stoppedAt := time.Now()
	stoppedAny, apiErr := s.clearNodeForSweepChangedOn(ctx, rec.NodeID, claim.id, stopRunning, confirmedStop)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if stoppedAny {
		if rec.Hardware, apiErr = s.captureSweepHardwareOn(hwCtx, rec.NodeID, prep.engines, stoppedAt); apiErr != nil {
			return SweepRecord{}, apiErr
		}
	} else {
		rec.Hardware = firstHW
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
	target := s.sweepTargetFor(rec.NodeID)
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
	if s.Closing() {
		return SweepRecord{}, Err("service_closing")
	}
	if s.ActiveSweepID() != "" {
		return SweepRecord{}, Conflict("sweep_active")
	}
	s.cancelOwnLeftoverRuns(target, rec)
	claim, apiErr := s.claimSweepOn(id, rec.NodeID, stopRunning, confirmedStop...)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	prepCtx, stopPrep := claim.prepareContext(ctx)
	defer stopPrep()
	fresh, loadErr := s.LoadSweep(id)
	if loadErr != nil {
		s.abortClaim(claim)
		return SweepRecord{}, loadErr
	}
	// Because claimSweepOn already set ActiveSweepID == id, a crash-interrupted batch whose
	// on-disk state is still "running" loads back as SweepStateRunning here; only terminal
	// states (completed/cancelled) indicate the batch changed while preflight ran.
	if fresh.State != SweepStateInterrupted && fresh.State != SweepStateRunning {
		s.abortClaim(claim)
		return SweepRecord{}, Conflict("sweep_not_interrupted")
	}
	rec = fresh
	if apiErr := s.clearNodeForSweepOn(prepCtx, rec.NodeID, id, stopRunning, confirmedStop); apiErr != nil {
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
	target := s.sweepTargetFor(rec.NodeID)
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
		outcome := s.runSweepItem(ctx, target, rec, i)
		if outcome != sweepItemCancelled && rec.Items[i].Status == SweepItemFailed {
			switch {
			case !target.Online():
				// A node that dropped mid-item pauses the batch; Continue resumes once it is back.
				rec.Items[i].Error, outcome = Err("node_offline"), sweepItemAbort
			case rec.Items[i].Error != nil && rec.Items[i].Error.Code == "dirty_service_requires_bound_recovery":
				// The host lock is still held by a crashed run; later items would fail the same way.
				rec.Items[i].Status, rec.Items[i].Error, outcome = SweepItemPending, nil, sweepItemAbort
				if ctx.Err() != nil {
					outcome = sweepItemCancelled // a cancel accepted while the service stopped still wins
				}
			}
		}
		switch outcome {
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
