package core

import (
	"context"
	"errors"
	"strings"
)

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
	ctx context.Context,
	sweepID string,
	selectLocked func() ([]*engineEntry, *ApiError),
	hasOrphanLocked func([]*engineEntry) bool,
	repeat bool,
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
		if apiErr != nil || len(targets) == 0 {
			s.mu.Unlock()
			return apiErr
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
			entry := s.services[id]
			if entry == nil && s.engine != nil && s.engine.state.ServiceID == id {
				entry = s.engine
			}
			if entry == nil || !isActiveServiceState(entry.state.State) {
				return nil, nil
			}
			return []*engineEntry{entry}, nil
		},
		func([]*engineEntry) bool { return s.orphanedServices[id] != nil },
		false,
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
			} else {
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
		func(targets []*engineEntry) bool {
			return s.orphan != nil || (len(targets) > 0 && targets[0].state.ServiceID != "" && s.orphanedServices[targets[0].state.ServiceID] != nil)
		},
		false,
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
			seen := map[*engineEntry]bool{}
			collect := func(entry *engineEntry) {
				if entry != nil && !seen[entry] && isActiveServiceState(entry.state.State) {
					seen[entry] = true
					targets = append(targets, entry)
				}
			}
			for _, entry := range s.services {
				collect(entry)
			}
			collect(s.engine)
			return targets, nil
		},
		func([]*engineEntry) bool { return s.orphan != nil || len(s.orphanedServices) > 0 },
		true,
	)
}
