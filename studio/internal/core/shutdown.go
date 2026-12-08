package core

import (
	"context"
	"errors"
	"strings"
	"time"
)

func (s *Service) beginExec() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.execClosed {
		return false
	}
	s.execWG.Add(1)
	return true
}

func (s *Service) Closing() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing
}

func (s *Service) SetKeepServicesOnShutdown(keep bool) {
	s.mu.Lock()
	s.keepServicesOnShutdown = ptr(keep)
	s.mu.Unlock()
}

func (s *Service) ShutdownWithOptions(ctx context.Context, stopServices bool) error {
	s.SetKeepServicesOnShutdown(!stopServices)
	return s.Shutdown(ctx)
}

func (s *Service) Shutdown(ctx context.Context) error {
	s.beginShutdown()
	select {
	case <-s.shutdownDone:
		return s.shutdownError()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) recordShutdownError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.shutdownErr == nil {
		s.shutdownErr = err
	}
	s.mu.Unlock()
}

func (s *Service) shutdownError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shutdownErr
}

func (s *Service) beginShutdown() {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		for _, t := range s.runs {
			if terminal(t.Task.State) {
				continue
			}
			if t.Task.Queued {
				t.Task.State, t.Task.Queued, t.Task.FinishedAt = "cancelled", false, ptr(now())
			} else {
				t.Task.State = "cancelling"
			}
			s.state(t)
		}
		s.cancel()
		s.mu.Unlock()
		s.CancelEnvironmentSetup()
		if s.chat != nil {
			s.chat.close()
		}
		s.closeNodesOnShutdown()
		go s.drainAndStopEnginesOnShutdown()
	})
}

func (s *Service) drainAndStopEnginesOnShutdown() {
	s.speedPreparing.Wait()
	<-s.queueDone
	s.waitSweepDone()
	s.waitEnvironmentDone()
	s.postSetupWG.Wait()
	s.mu.Lock()
	s.execClosed = true
	s.mu.Unlock()
	s.execWG.Wait()
	if s.workerPool != nil {
		s.workerPool.Close()
	}
	waitEntries, orphanDones, keepStandalone := s.stopManagedEnginesForShutdown()
	for _, e := range waitEntries {
		<-e.done
	}
	for _, done := range orphanDones {
		<-done
	}
	discCtx, discCancel := context.WithTimeout(context.Background(), 10*time.Second)
	discErr := s.localOwner.disconnect(discCtx, !keepStandalone)
	discCancel()
	s.recordShutdownError(discErr)
	s.cleanupUpdateStagingOnShutdown()
	close(s.shutdownDone)
}

func (s *Service) stopManagedEnginesForShutdown() ([]*engineEntry, []<-chan struct{}, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keepStandalone := EffectiveKeepServicesOnQuitValue(s.settings)
	if s.keepServicesOnShutdown != nil {
		keepStandalone = *s.keepServicesOnShutdown
	}
	var waitEntries []*engineEntry
	seenEntries := map[*engineEntry]bool{}
	handleEntry := func(e *engineEntry) {
		if e == nil || seenEntries[e] {
			return
		}
		seenEntries[e] = true
		if normalizeEngineOrigin(e.state.Origin) == EngineOriginStandalone && keepStandalone && (e.state.State == "starting" || e.state.State == "running") {
			s.detachEngineLocked(e)
		} else {
			s.stopEngineLocked(e)
		}
		waitEntries = append(waitEntries, e)
	}
	handleEntry(s.engine)
	for _, svc := range s.services {
		handleEntry(svc)
	}
	var orphanDones []<-chan struct{}
	collectOrphan := func(o *orphanEngine) {
		if o != nil && o.state.State == "stopping" && o.done != nil {
			orphanDones = append(orphanDones, o.done)
		}
	}
	collectOrphan(s.orphan)
	for _, orphan := range s.orphanedServices {
		collectOrphan(orphan)
	}
	return waitEntries, orphanDones, keepStandalone
}

func (s *Service) admitRunLocked() *ApiError { return s.admitRunForLocked("") }

func (s *Service) sweepBlocksLocked(sweepID string) *ApiError {
	if s.localSweepBlocksLocked(sweepID) {
		return Conflict("sweep_active")
	}
	return nil
}

func (s *Service) localSweepBlocksLocked(sweepID string) bool {
	return s.activeSweep != "" && s.activeSweepNode == LocalNodeID && sweepID != s.activeSweep
}

func (s *Service) admitRunForLocked(sweepID string) *ApiError {
	if s.localSweepBlocksLocked(sweepID) {
		return Conflict("sweep_active")
	}
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return apiErr
	}
	if s.hasActiveVenvUpgradeLocked() {
		return engineUpdatingError()
	}
	for _, t := range s.runs {
		if t.Task.ContextSpeed != nil && !terminal(t.Task.State) {
			return Conflict("context_speed_preparing")
		}
	}
	if (s.engine != nil && s.engine.state.State == "stopping") || (s.orphan != nil && s.orphan.state.State == "stopping") {
		return Err("engine_stopping")
	}
	return nil
}

func (s *Service) admitDownloadLocked() *ApiError {
	if s.closing {
		return Err("service_closing")
	}
	if s.updateApplying {
		return Conflict("update_applying")
	}
	if s.deletingAssets > 0 {
		return workspaceBusyError()
	}
	return nil
}

func (s *Service) runsActiveLocked() bool {
	for _, t := range s.runs {
		if !terminal(t.Task.State) {
			return true
		}
	}
	return false
}

func stopContextError(ctx context.Context) *ApiError {
	if ctx == nil || ctx.Err() == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Err("engine_stop_failed")
	}
	return Err("cancelled")
}

func (s *Service) stopEntriesAndWait(
	ctx context.Context, sweepID string,
	selectLocked func() ([]*engineEntry, *ApiError),
	pendingLaunchLocked func() <-chan struct{},
	hasOrphanLocked func([]*engineEntry) bool, repeat bool,
) *ApiError {
	for {
		if apiErr := stopContextError(ctx); apiErr != nil {
			return apiErr
		}
		s.mu.Lock()
		if apiErr := stopContextError(ctx); apiErr != nil {
			s.mu.Unlock()
			return apiErr
		}
		if apiErr := s.sweepBlocksLocked(sweepID); apiErr != nil {
			s.mu.Unlock()
			return apiErr
		}
		targets, apiErr := selectLocked()
		if apiErr != nil {
			s.mu.Unlock()
			return apiErr
		}
		if len(targets) == 0 {
			var waitLaunch <-chan struct{}
			if pendingLaunchLocked != nil {
				waitLaunch = pendingLaunchLocked()
			}
			if waitLaunch == nil {
				s.mu.Unlock()
				return nil
			}
			if s.runsActiveLocked() {
				s.mu.Unlock()
				return Err("run_active")
			}
			s.mu.Unlock()
			select {
			case <-waitLaunch:
				continue
			case <-ctx.Done():
				return stopContextError(ctx)
			}
		}
		if s.runsActiveLocked() {
			s.mu.Unlock()
			return Err("run_active")
		}
		for _, entry := range targets {
			s.stopEngineLocked(entry)
		}
		s.mu.Unlock()

		for _, entry := range targets {
			if entry.done == nil {
				continue
			}
			select {
			case <-entry.done:
			case <-ctx.Done():
				return stopContextError(ctx)
			}
		}

		s.mu.Lock()
		if hasOrphanLocked(targets) {
			s.mu.Unlock()
			return Err("engine_orphaned")
		}
		for _, entry := range targets {
			if entry.state.State != "stopped" && entry.state.State != "failed" {
				s.mu.Unlock()
				return Err("engine_stop_failed")
			}
		}
		s.mu.Unlock()
		if !repeat {
			return nil
		}
	}
}

func (s *Service) anyPendingLaunchLocked() <-chan struct{} {
	if s.startingEngineDone != nil {
		return s.startingEngineDone
	}
	for _, ch := range s.startingServices {
		if ch != nil {
			return ch
		}
	}
	return nil
}

func (s *Service) StopEngine() (EngineState, *ApiError) {
	for {
		s.mu.Lock()
		if apiErr := s.sweepBlocksLocked(""); apiErr != nil {
			s.mu.Unlock()
			return EngineState{}, apiErr
		}
		if s.runsActiveLocked() {
			s.mu.Unlock()
			return EngineState{}, Err("run_active")
		}
		if s.engine != nil && isActiveServiceState(s.engine.state.State) {
			s.stopEngineLocked(s.engine)
			st := clone(s.engine.state)
			s.mu.Unlock()
			return st, nil
		}
		if waitLaunch := s.startingEngineDone; waitLaunch != nil {
			s.mu.Unlock()
			<-waitLaunch
			continue
		}
		if s.engine != nil {
			st := clone(s.engine.state)
			s.mu.Unlock()
			return st, nil
		}
		if st, ok := s.stopPrimaryManagedServiceLocked(); ok {
			s.mu.Unlock()
			return st, nil
		}
		if waitLaunch := s.anyPendingLaunchLocked(); waitLaunch != nil {
			s.mu.Unlock()
			<-waitLaunch
			continue
		}
		s.mu.Unlock()
		return EngineState{State: "stopped"}, nil
	}
}

func (s *Service) StopManagedServiceAndWait(ctx context.Context, serviceID string) *ApiError {
	return s.stopManagedServiceAndWait(ctx, serviceID, "")
}

func (s *Service) stopManagedServiceAndWait(ctx context.Context, serviceID, sweepID string) *ApiError {
	id := strings.TrimSpace(serviceID)
	if id == "" {
		return Err("invalid_request")
	}
	return s.stopEntriesAndWait(ctx, sweepID,
		func() ([]*engineEntry, *ApiError) {
			if s.orphanedServices[id] != nil {
				return nil, Err("engine_orphaned")
			}
			if entry := s.findManagedEntryLocked(id); entry != nil && isActiveServiceState(entry.state.State) {
				return []*engineEntry{entry}, nil
			}
			return nil, nil
		},
		func() <-chan struct{} { return s.startingServices[id] },
		func([]*engineEntry) bool { return s.orphanedServices[id] != nil }, false,
	)
}

func (s *Service) StopPrimaryEngineAndWait(ctx context.Context) *ApiError {
	return s.stopEntriesAndWait(ctx, "",
		func() ([]*engineEntry, *ApiError) {
			if s.orphan != nil {
				return nil, Err("engine_orphaned")
			}
			var entry *engineEntry
			if s.engine != nil {
				if isActiveServiceState(s.engine.state.State) {
					entry = s.engine
				}
			} else if s.startingEngineDone == nil {
				for _, st := range s.managedServicesLocked() {
					if st.ServiceID != "" {
						if e := s.services[st.ServiceID]; e != nil && isActiveServiceState(e.state.State) {
							entry = e
							break
						}
					}
				}
			}
			if entry == nil {
				return nil, nil
			}
			return []*engineEntry{entry}, nil
		},
		func() <-chan struct{} {
			if s.startingEngineDone != nil {
				return s.startingEngineDone
			}
			if s.engine != nil {
				return nil
			}
			return s.anyPendingLaunchLocked()
		},
		func(targets []*engineEntry) bool {
			return s.orphan != nil || (len(targets) > 0 && targets[0].state.ServiceID != "" && s.orphanedServices[targets[0].state.ServiceID] != nil)
		}, false,
	)
}

func (s *Service) StopActiveServicesAndWait(ctx context.Context) *ApiError {
	return s.stopActiveServicesAndWait(ctx, "")
}

func (s *Service) stopActiveServicesAndWait(ctx context.Context, sweepID string) *ApiError {
	return s.stopEntriesAndWait(ctx, sweepID,
		func() ([]*engineEntry, *ApiError) {
			if s.orphan != nil || len(s.orphanedServices) > 0 {
				return nil, Err("engine_orphaned")
			}
			var targets []*engineEntry
			s.forEachActiveEntryLocked(func(entry *engineEntry) { targets = append(targets, entry) })
			return targets, nil
		},
		s.anyPendingLaunchLocked,
		func([]*engineEntry) bool { return s.orphan != nil || len(s.orphanedServices) > 0 }, true,
	)
}
