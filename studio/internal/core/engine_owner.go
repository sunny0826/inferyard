package core

import (
	"cmp"
	"encoding/json"
	"inferyard/studio/internal/l10n"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

type engineOwner struct {
	ServiceID         string                  `json:"service_id,omitempty"`
	Local             bool                    `json:"local,omitempty"`
	Origin            string                  `json:"origin,omitempty"`
	Family            string                  `json:"family,omitempty"`
	Adapter           string                  `json:"adapter,omitempty"`
	Executable        string                  `json:"executable,omitempty"`
	Engine            string                  `json:"engine,omitempty"`
	Model             string                  `json:"model,omitempty"`
	ModelName         string                  `json:"model_name,omitempty"`
	ModelKind         string                  `json:"model_kind,omitempty"`
	ServedModel       string                  `json:"served_model,omitempty"`
	Port              int                     `json:"port,omitempty"`
	RequestedPort     int                     `json:"requested_port,omitempty"`
	LANAccess         bool                    `json:"lan_access,omitempty"`
	EstimatedMemoryGB float64                 `json:"estimated_memory_gb,omitempty"`
	ContextSize       int64                   `json:"context_size,omitempty"`
	GPULayers         *int                    `json:"gpu_layers,omitempty"`
	Threads           *int                    `json:"threads,omitempty"`
	ExtraArgs         []string                `json:"extra_args,omitempty"`
	WebURL            string                  `json:"web_url,omitempty"`
	StartedAt         string                  `json:"started_at,omitempty"`
	ProcessGroup      int64                   `json:"process_group,omitempty"`
	Workers           []engineProcessIdentity `json:"workers,omitempty"`
	PID               int64                   `json:"pid"`
	StartTicks        int64                   `json:"start_ticks"`
	Endpoint          string                  `json:"endpoint"`
	LogFile           string                  `json:"log_file"`
	Candidate         string                  `json:"candidate"`
}

type orphanEngine struct {
	owner engineOwner
	path  string
	state EngineState
	done  chan struct{}
}

func ownerPath(workspace string) string        { return filepath.Join(workspace, "logs", "engine-owner.json") }
func serviceOwnersDir(workspace string) string { return filepath.Join(workspace, "engine-owners") }
func serviceOwnerPath(workspace, serviceID string) string {
	return filepath.Join(serviceOwnersDir(workspace), serviceID+".json")
}

func lockEngineOwner(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockOwnerFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { unlockOwnerFile(f); f.Close() }, nil
}

func ownerToEngineState(owner engineOwner, state, origin, serviceID, logPath string, port int, adopted bool, failure *ApiError) EngineState {
	return EngineState{
		ServiceID: serviceID, State: state, Adopted: adopted, Local: owner.Local, Origin: origin,
		Family: owner.Family, Adapter: owner.Adapter, Executable: owner.Executable, EngineName: owner.Engine,
		Model: owner.Model, ModelName: owner.ModelName, ModelKind: owner.ModelKind, ServedModel: owner.ServedModel,
		Port: port, RequestedPort: owner.RequestedPort, LANAccess: owner.LANAccess,
		EstimatedMemoryGB: owner.EstimatedMemoryGB, ContextSize: owner.ContextSize,
		GPULayers: cloneValPtr(owner.GPULayers), Threads: cloneValPtr(owner.Threads),
		ExtraArgs: append([]string(nil), owner.ExtraArgs...), StartedAt: owner.StartedAt,
		Pid: owner.PID, StartTicks: owner.StartTicks, Endpoint: owner.Endpoint,
		LogPath: logPath, Candidate: owner.Candidate, Error: failure,
	}
}

func (s *Service) persistEngineOwnerAt(e *engineEntry, path string) *ApiError {
	webURL := ""
	if !e.state.WebUIDisabled && e.state.Endpoint != "" {
		webURL = e.state.Endpoint
	}
	owner := engineOwner{
		ServiceID: e.state.ServiceID, PID: e.state.Pid, Local: e.state.Local,
		Origin: normalizeEngineOrigin(e.state.Origin), Family: e.state.Family, Adapter: e.state.Adapter,
		Executable: e.state.Executable, Engine: e.state.EngineName, Model: e.state.Model,
		ModelName: e.state.ModelName, ModelKind: e.state.ModelKind, ServedModel: e.state.ServedModel,
		Port: e.state.Port, RequestedPort: e.state.RequestedPort, LANAccess: e.state.LANAccess,
		EstimatedMemoryGB: e.state.EstimatedMemoryGB, ContextSize: e.state.ContextSize,
		GPULayers: cloneValPtr(e.state.GPULayers), Threads: cloneValPtr(e.state.Threads),
		ExtraArgs: append([]string(nil), e.state.ExtraArgs...), WebURL: webURL,
		StartedAt: e.state.StartedAt, Endpoint: e.state.Endpoint,
		LogFile: filepath.Base(e.state.LogPath), Candidate: filepath.Base(e.state.Candidate),
	}
	if owner.Local {
		owner.ProcessGroup = owner.PID
	}
	e.owner, e.ownerPath = owner, path
	ticks, err := s.processTicks(e.state.Pid)
	if err != nil || ticks <= 0 {
		return &ApiError{Code: "service_identity_unreadable", Message: l10n.TR("core.engine.err.start_identity_unreadable")}
	}
	owner.StartTicks = ticks
	e.owner, e.state.StartTicks = owner, ticks
	if err := writeEngineOwner(path, owner); err != nil {
		return &ApiError{Code: "engine_owner_write_failed", Message: l10n.TR("core.engine.err.owner_write_failed")}
	}
	e.pidSnapshot = buildOwnerPIDSnapshot(e.state.Pid, owner)
	return nil
}

func removeEngineOwner(path string, expected engineOwner) error {
	unlock, err := lockEngineOwner(path)
	if err != nil {
		return err
	}
	defer unlock()
	return removeEngineOwnerLocked(path, expected)
}

func removeEngineOwnerLocked(path string, expected engineOwner) error {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var current engineOwner
	if json.Unmarshal(raw, &current) != nil {
		return os.ErrInvalid
	}
	if !reflect.DeepEqual(current, expected) {
		return nil
	}
	if err = os.Remove(path); os.IsNotExist(err) {
		return nil
	}
	return err
}

func writeEngineOwner(path string, owner engineOwner) error {
	unlock, err := lockEngineOwner(path)
	if err != nil {
		return err
	}
	defer unlock()
	raw, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	return writeFileExclusive(path, raw, 0o700, 0)
}

func validOwner(owner engineOwner) bool {
	if owner.Origin != "" && !validEngineOrigin(owner.Origin) {
		return false
	}
	if owner.Local && owner.ProcessGroup != owner.PID || !owner.Local && (owner.ProcessGroup != 0 || len(owner.Workers) != 0) {
		return false
	}
	seen := map[int64]bool{owner.PID: true}
	for _, worker := range owner.Workers {
		if worker.PID <= 0 || worker.StartTicks < owner.StartTicks || seen[worker.PID] {
			return false
		}
		seen[worker.PID] = true
	}
	if owner.PID <= 0 || owner.StartTicks <= 0 || owner.LogFile == "" || owner.Candidate == "" {
		return false
	}
	for _, name := range []string{owner.LogFile, owner.Candidate} {
		if name == "." || name == ".." || filepath.Base(name) != name {
			return false
		}
	}
	u, err := url.Parse(owner.Endpoint)
	return err == nil && u.Scheme == "http" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == "" && u.Port() != "" && isAllowedBindHost(u.Hostname(), owner.LANAccess)
}

func (s *Service) detectEngineOwner() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detectEngineOwnerLocked()
}

func (s *Service) detectEngineOwnerLocked() {
	workspace := str(workspaceRoot(s.settings))
	if workspace == "" {
		return
	}
	if orphan, _ := s.inspectOwnerFileLocked(workspace, ownerPath(workspace), "", true); orphan != nil {
		s.orphan = orphan
		s.Bus.Publish("engine.state", map[string]any{"engine": clone(orphan.state)})
	}
	dir := serviceOwnersDir(workspace)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	changed := false
	for _, name := range names {
		fileID := strings.TrimSuffix(name, ".json")
		if fileID == "" || s.services[fileID] != nil || s.orphanedServices[fileID] != nil {
			continue
		}
		orphan, adopted := s.inspectOwnerFileLocked(workspace, filepath.Join(dir, name), fileID, false)
		if adopted {
			changed = true
		} else if orphan != nil {
			s.orphanedServices[orphan.state.ServiceID] = orphan
			changed = true
		}
	}
	if changed {
		s.publishServicesStateLocked()
	}
}

func (s *Service) inspectOwnerFileLocked(workspace, path, fallbackServiceID string, legacy bool) (*orphanEngine, bool) {
	raw, readErr := os.ReadFile(path)
	if os.IsNotExist(readErr) {
		return nil, false
	}
	var owner engineOwner
	var failure *ApiError
	if readErr != nil || json.Unmarshal(raw, &owner) != nil || !validOwner(owner) {
		failure = &ApiError{Code: "engine_owner_invalid", Message: l10n.TR("core.engine.err.owner_invalid")}
		if !legacy {
			owner.ServiceID = fallbackServiceID
		}
	} else {
		if !legacy {
			owner.ServiceID = cmp.Or(owner.ServiceID, fallbackServiceID)
		}
		isStandalone := !legacy || normalizeEngineOrigin(owner.Origin) == EngineOriginStandalone
		same, idErr := s.ownedTreeAlive(&owner, path)
		if idErr == nil && !same {
			if isStandalone && s.recordExitedWhileAwayLocked(workspace, owner) != nil {
				failure = &ApiError{Code: "service_exit_notice_write_failed", Message: l10n.TR("core.engine.err.exit_notice_write_failed")}
			}
			if failure == nil {
				if removeEngineOwner(path, owner) == nil {
					return nil, false
				}
				failure = &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.owner_remove_failed")}
			}
		} else if idErr == nil && same && isStandalone {
			s.adoptStandaloneServiceLocked(workspace, path, owner, legacy)
			return nil, true
		} else if idErr != nil {
			failure = &ApiError{Code: "service_identity_unreadable", Message: l10n.TR("core.engine.err.orphan_identity_unreadable")}
		}
	}
	serviceID, origin := owner.ServiceID, normalizeEngineOrigin(owner.Origin)
	if !legacy {
		origin, serviceID = EngineOriginStandalone, cmp.Or(serviceID, fallbackServiceID)
	}
	state := ownerToEngineState(owner, "orphaned", origin, serviceID, owner.LogFile, owner.Port, false, failure)
	state.Adapter, state.Executable, state.ModelKind, state.ServedModel = "", "", "", ""
	state.ContextSize, state.GPULayers, state.Threads, state.ExtraArgs, state.StartedAt = 0, nil, nil, nil, ""
	return &orphanEngine{owner: owner, path: path, state: state}, false
}

func (s *Service) processTicks(pid int64) (int64, error) {
	if s.identityReader != nil {
		return s.identityReader(pid)
	}
	return processStartTicks(pid)
}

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
	switch {
	case id != "":
		e = s.orphanedServices[id]
	case s.orphan != nil:
		e = s.orphan
	default:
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
	same, err := s.ownedTreeAlive(&e.owner, e.path)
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
	e.state.State, e.state.Error, e.done = "stopping", nil, make(chan struct{})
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
		if removeEngineOwnerLocked(e.path, owner) != nil {
			return clone(e.state), ownerRemovalError()
		}
	} else if err == nil {
		if rmErr := os.Remove(e.path); rmErr != nil && !os.IsNotExist(rmErr) {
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

func (s *Service) terminateOwnerProcess(owner *engineOwner, path string) *ApiError {
	if owner.Local {
		return s.terminateOwnedTree(owner, path)
	}
	for _, sig := range []os.Signal{syscall.SIGTERM, os.Kill} {
		same, err := s.ownedTreeAlive(owner, path)
		if err != nil {
			return orphanIdentityError()
		}
		if !same {
			return nil
		}
		if err := s.signalOwnedPID(owner.PID, sig); err != nil {
			if same, checkErr := s.ownedTreeAlive(owner, path); checkErr == nil && !same {
				return nil
			}
			return &ApiError{Code: "engine_stop_failed", Message: l10n.TR("core.engine.err.orphan_stop_failed")}
		}
		same, err = s.waitOwnerExit(owner, path)
		if err != nil {
			return orphanIdentityError()
		}
		if !same {
			return nil
		}
		if sig == os.Kill {
			return &ApiError{Code: "engine_stop_failed", Message: l10n.TR("core.engine.err.orphan_still_running")}
		}
	}
	return nil
}

func (s *Service) waitOwnerExit(owner *engineOwner, path string) (bool, error) {
	timeout := cmp.Or(s.orphanStopTimeout, 10*time.Second)
	timer, ticker := time.NewTimer(timeout), time.NewTicker(25*time.Millisecond)
	defer timer.Stop()
	defer ticker.Stop()
	for {
		same, err := s.ownedTreeAlive(owner, path)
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

func (s *Service) stopOrphan(e *orphanEngine) {
	defer close(e.done)
	failure := s.terminateOwnerProcess(&e.owner, e.path)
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
	if removeEngineOwner(e.path, e.owner) != nil {
		return &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.owner_remove_failed")}
	}
	s.detachOrphanEntryLocked(e, false)
	return nil
}
