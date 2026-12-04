package core

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
)

// sweepClaim owns the queue lock from claim until the background run, or abort, closes done.
type sweepClaim struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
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

// claimSweep claims this machine.
func (s *Service) claimSweep(id string, stopRunning bool, confirmedStop ...string) (*sweepClaim, *ApiError) {
	return s.claimSweepOn(id, LocalNodeID, stopRunning, confirmedStop...)
}

// claimSweepOn checks every precondition and takes the queue lock for nodeID in one critical section.
func (s *Service) claimSweepOn(id, nodeID string, stopRunning bool, confirmedStop ...string) (*sweepClaim, *ApiError) {
	local := isLocalNode(nodeID)
	var remoteBusy []string
	remoteRuns := false
	if !local {
		snap, apiErr := s.onlineNode(nodeID)
		if apiErr != nil {
			return nil, apiErr
		}
		remoteBusy, remoteRuns = remoteSweepBusy(snap)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closing:
		return nil, Err("service_closing")
	case s.activeSweep != "":
		return nil, Conflict("sweep_active")
	case local && s.runsActiveLocked(), remoteRuns:
		return nil, Err("run_active")
	case local && (s.orphan != nil || len(s.orphanedServices) > 0):
		return nil, Err("engine_orphaned")
	}
	busy := remoteBusy
	if local {
		busy = s.sweepBusyServicesLocked()
	}
	if len(busy) > 0 && (!stopRunning || hasUnconfirmedBusyServices(busy, confirmedStop)) {
		e := Conflict("sweep_services_running")
		e.Details["services"] = busy
		return nil, e
	}
	ctx, cancel := context.WithCancel(s.ctx)
	c := &sweepClaim{id: id, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	s.activeSweep, s.activeSweepNode, s.sweepCancel, s.sweepDone, s.sweepUserCancelled = id, cmp.Or(nodeID, LocalNodeID), cancel, c.done, false
	return c, nil
}

func (s *Service) releaseSweep(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep == id {
		s.activeSweep, s.activeSweepNode, s.sweepCancel, s.sweepUserCancelled = "", "", nil, false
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

// clearNodeForSweep clears this machine.
func (s *Service) clearNodeForSweep(ctx context.Context, sweepID string, stopRunning bool, confirmedStop []string) *ApiError {
	return s.clearNodeForSweepOn(ctx, LocalNodeID, sweepID, stopRunning, confirmedStop)
}

// clearNodeForSweepOn stops confirmed services and verifies the node is idle before the batch starts.
func (s *Service) clearNodeForSweepOn(ctx context.Context, nodeID, sweepID string, stopRunning bool, confirmedStop []string) *ApiError {
	_, err := s.clearNodeForSweepChangedOn(ctx, nodeID, sweepID, stopRunning, confirmedStop)
	return err
}

func (s *Service) clearNodeForSweepChangedOn(ctx context.Context, nodeID, sweepID string, stopRunning bool, confirmedStop []string) (bool, *ApiError) {
	busyErr := func(busy []string) *ApiError {
		e := Conflict("sweep_services_running")
		e.Details["services"] = busy
		return e
	}
	stoppedAny := false
	if stopRunning {
		busy, apiErr := s.sweepNodeBusy(nodeID)
		if apiErr != nil {
			return false, apiErr
		}
		if hasUnconfirmedBusyServices(busy, confirmedStop) {
			return false, busyErr(busy)
		}
		if len(busy) > 0 {
			if isLocalNode(nodeID) {
				apiErr = s.stopActiveServicesAndWait(ctx, sweepID)
			} else {
				apiErr = s.stopRemoteServicesForSweep(ctx, nodeID, sweepID)
			}
			if apiErr != nil {
				return false, apiErr
			}
			stoppedAny = true
		}
	}
	busy, apiErr := s.sweepNodeBusy(nodeID)
	if apiErr != nil {
		return false, apiErr
	}
	if len(busy) > 0 {
		return false, busyErr(busy)
	}
	return stoppedAny, nil
}
