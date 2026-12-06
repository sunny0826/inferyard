package core

import (
	"encoding/json"
	"inferyard/studio/internal/l10n"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func (s *Service) actOnOrphan(serviceID string, missingErr *ApiError, fn func(*orphanEngine) (EngineState, *ApiError)) (EngineState, *ApiError) {
	id := strings.TrimSpace(serviceID)
	if missingErr != nil && serviceID != "" && id == "" {
		return EngineState{}, Err("invalid_request")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return EngineState{}, Err("service_closing")
	}
	if s.runsActiveLocked() {
		return EngineState{}, Err("run_active")
	}
	var e *orphanEngine
	if id != "" {
		e = s.orphanedServices[id]
	} else if s.orphan != nil {
		e = s.orphan
	} else {
		e = s.firstOrphanServiceLocked()
	}
	if e == nil {
		if missingErr != nil {
			return EngineState{}, missingErr
		}
		return EngineState{State: "stopped"}, nil
	}
	return fn(e)
}

func (s *Service) StopOrphanEngine() (EngineState, *ApiError) {
	return s.actOnOrphan("", nil, s.stopOrphanEntryLocked)
}

func (s *Service) DiscardOrphanRecord() (EngineState, *ApiError) {
	return s.actOnOrphan("", Conflict("no_orphan_record"), s.discardOrphanEntryLocked)
}

func (s *Service) stopOrphanEntryLocked(e *orphanEngine) (EngineState, *ApiError) {
	if e.state.State == "stopping" {
		return clone(e.state), nil
	}
	if !validOwner(e.owner) {
		return clone(e.state), e.state.Error
	}
	same, err := s.orphanIdentity(e)
	if err != nil {
		e.state.Error = orphanIdentityError()
		s.Bus.Publish("engine.state", map[string]any{"engine": clone(e.state)})
		s.publishServicesStateLocked()
		return clone(e.state), e.state.Error
	}
	if !same {
		if err := s.clearOrphanLocked(e); err != nil {
			return clone(e.state), err
		}
		return EngineState{State: "stopped"}, nil
	}
	e.state.State, e.state.Error = "stopping", nil
	e.done = make(chan struct{})
	s.Bus.Publish("engine.state", map[string]any{"engine": clone(e.state)})
	s.publishServicesStateLocked()
	go s.stopOrphan(e)
	return clone(e.state), nil
}

func (s *Service) discardOrphanEntryLocked(e *orphanEngine) (EngineState, *ApiError) {
	if e.state.State == "stopping" {
		return clone(e.state), Err("engine_stopping")
	}
	unlock, err := lockEngineOwner(e.path)
	if err != nil {
		return clone(e.state), ownerRemovalError()
	}
	defer unlock()
	raw, err := os.ReadFile(e.path)
	if err != nil && !os.IsNotExist(err) {
		return clone(e.state), ownerRemovalError()
	}
	var owner engineOwner
	if err == nil && json.Unmarshal(raw, &owner) == nil && validOwner(owner) {
		same, identityErr := s.ownedTreeAlive(&owner, "")
		if owner.Local && identityErr != nil {
			return clone(e.state), orphanIdentityError()
		}
		if identityErr == nil && same {
			return clone(e.state), &ApiError{Code: "engine_orphaned", Message: l10n.TR("core.engine.err.orphan_still_matches")}
		}
		if err := removeEngineOwnerLocked(e.path, owner); err != nil {
			return clone(e.state), ownerRemovalError()
		}
	} else if err == nil {
		if err := os.Remove(e.path); err != nil && !os.IsNotExist(err) {
			return clone(e.state), ownerRemovalError()
		}
	}
	s.detachOrphanEntryLocked(e, true)
	return EngineState{State: "stopped"}, nil
}

func orphanIdentityError() *ApiError {
	return &ApiError{Code: "service_identity_unreadable", Message: l10n.TR("core.engine.err.orphan_tree_identity_unreadable")}
}

func ownerRemovalError() *ApiError {
	return &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.owner_read_or_remove_failed")}
}

func (s *Service) orphanIdentity(e *orphanEngine) (bool, error) {
	return s.ownedTreeAlive(&e.owner, e.path)
}

func (s *Service) stopOrphan(e *orphanEngine) {
	defer close(e.done)
	var failure *ApiError
	if e.owner.Local {
		failure = s.terminateOwnedTree(&e.owner, e.path)
	} else {
		for _, sig := range []os.Signal{syscall.SIGTERM, os.Kill} {
			same, err := s.orphanIdentity(e)
			if err != nil {
				failure = orphanIdentityError()
				break
			}
			if !same {
				break
			}
			if err := s.signalOwnedPID(e.owner.PID, sig); err != nil {
				if same, idErr := s.orphanIdentity(e); idErr == nil && !same {
					break
				}
				failure = &ApiError{Code: "engine_stop_failed", Message: l10n.TR("core.engine.err.orphan_stop_failed")}
				break
			}
			same, err = s.waitOrphan(e)
			if err != nil {
				failure = orphanIdentityError()
				break
			}
			if !same {
				break
			}
			if sig == os.Kill {
				failure = &ApiError{Code: "engine_stop_failed", Message: l10n.TR("core.engine.err.orphan_still_running")}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if failure == nil {
		failure = s.clearOrphanLocked(e)
	}
	if failure != nil {
		e.state.State, e.state.Error = "orphaned", failure
		s.Bus.Publish("engine.state", map[string]any{"engine": clone(e.state)})
		s.publishServicesStateLocked()
	}
}

func (s *Service) waitOrphan(e *orphanEngine) (bool, error) {
	timeout := 10 * time.Second
	if s.orphanStopTimeout > 0 {
		timeout = s.orphanStopTimeout
	}
	timer := time.NewTimer(timeout)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer timer.Stop()
	defer ticker.Stop()
	for {
		same, err := s.orphanIdentity(e)
		if err != nil || !same {
			return same, err
		}
		select {
		case <-timer.C:
			return true, nil
		case <-ticker.C:
		}
	}
}

func (s *Service) signalOwnedPID(pid int64, sig os.Signal) error {
	if s.processSignal != nil {
		return s.processSignal(pid, sig)
	}
	process, err := os.FindProcess(int(pid))
	if err != nil {
		return err
	}
	defer process.Release()
	if runtime.GOOS == "windows" || sig == os.Kill {
		return process.Kill()
	}
	return process.Signal(sig)
}

func (s *Service) detachOrphanEntryLocked(e *orphanEngine, clearStoppedEngine bool) {
	if s.orphan == e {
		s.orphan = nil
	}
	if e.state.ServiceID != "" && s.orphanedServices[e.state.ServiceID] == e {
		delete(s.orphanedServices, e.state.ServiceID)
	}
	if clearStoppedEngine && s.engine != nil && (s.engine.state.State == "failed" || s.engine.state.State == "stopped") {
		s.engine = nil
	}
	s.Bus.Publish("engine.state", map[string]any{"engine": s.primaryManagedServiceLocked()})
	s.publishServicesStateLocked()
}

func (s *Service) clearOrphanLocked(e *orphanEngine) *ApiError {
	if err := removeEngineOwner(e.path, e.owner); err != nil {
		return &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.owner_remove_failed")}
	}
	s.detachOrphanEntryLocked(e, false)
	return nil
}
