package core

import (
	"bytes"
	"cmp"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultAdoptPollInterval = time.Second
	exitNoticeLogTailLines   = 12
	ExitHintOOM              = "oom"
	ExitHintPortInUse        = "port_in_use"
)

type ServiceExitNotice struct {
	ID            string   `json:"id"`
	ServiceID     string   `json:"service_id,omitempty"`
	PresetName    string   `json:"preset_name,omitempty"`
	Model         string   `json:"model"`
	Engine        string   `json:"engine"`
	Port          int      `json:"port,omitempty"`
	RequestedPort int      `json:"requested_port,omitempty"`
	LANAccess     bool     `json:"lan_access,omitempty"`
	ContextSize   int64    `json:"context_size,omitempty"`
	GPULayers     *int     `json:"gpu_layers,omitempty"`
	Threads       *int     `json:"threads,omitempty"`
	ExtraArgs     []string `json:"extra_args,omitempty"`
	LogPath       string   `json:"log_path,omitempty"`
	ExitedAt      string   `json:"exited_at,omitempty"`
	DetectedAt    string   `json:"detected_at,omitempty"`
	ExitCode      *int     `json:"exit_code,omitempty"`
	WhileAway     bool     `json:"while_away"`
	LogTail       []string `json:"log_tail,omitempty"`
	Hint          string   `json:"hint,omitempty"`
	Dismissed     bool     `json:"dismissed,omitempty"`
}

func (s *Service) adoptPollPeriod() time.Duration { return cmp.Or(s.adoptPollInterval, defaultAdoptPollInterval) }

func prepareAdoptedStandaloneService(workspace, path string, owner engineOwner, migrateLegacy bool) *engineEntry {
	serviceID := owner.ServiceID
	if serviceID == "" {
		modelKey, engineKey := cmp.Or(owner.ModelName, owner.Model), cmp.Or(owner.Engine, owner.Family)
		if modelKey != "" && engineKey != "" {
			serviceID = ServiceIDFor(modelKey, engineKey)
		} else {
			serviceID = sanitizeSlugPart(owner.Candidate, 48)
		}
		owner.ServiceID = serviceID
	}
	if migrateLegacy && workspace != "" {
		if newPath := serviceOwnerPath(workspace, serviceID); writeEngineOwner(newPath, owner) == nil {
			_ = os.Remove(path)
			path = newPath
		}
	}
	port := cmp.Or(owner.Port, portFromEndpoint(owner.Endpoint))
	logPath := owner.LogFile
	if logPath != "" && !filepath.IsAbs(logPath) {
		logPath = filepath.Join(workspace, "logs", logPath)
	}
	healthy := owner.Endpoint != "" && checkEngineHealth(&http.Client{Timeout: 500 * time.Millisecond}, owner.Endpoint, owner.Local, owner.Family)
	initialState := "starting"
	if healthy {
		initialState = "running"
	}
	return &engineEntry{
		ownerPath: path, owner: owner, pidSnapshot: buildOwnerPIDSnapshot(owner.PID, owner),
		family: owner.Family, wasHealthy: healthy, adopted: true,
		stop: make(chan struct{}), detach: make(chan struct{}), done: make(chan struct{}),
		state: ownerToEngineState(owner, initialState, EngineOriginStandalone, serviceID, logPath, port, true, nil),
	}
}

func (s *Service) installAdoptedStandaloneServiceLocked(entry *engineEntry) bool {
	if entry == nil || entry.state.ServiceID == "" || s.services[entry.state.ServiceID] != nil || s.orphanedServices[entry.state.ServiceID] != nil {
		return false
	}
	s.services[entry.state.ServiceID] = entry
	s.publishEngineLocked(entry)
	go s.monitorAdoptedEngine(entry)
	return true
}

func (s *Service) monitorAdoptedEngine(e *engineEntry) {
	defer close(e.done)
	health, ticker := &http.Client{Timeout: 2 * time.Second}, time.NewTicker(s.adoptPollPeriod())
	defer ticker.Stop()
	var lastMemSample time.Time
	for {
		select {
		case <-e.detach:
			return
		case <-e.stop:
			if inferyard.IsStrataServerFamily(e.family) && e.wasHealthy && e.state.Endpoint != "" {
				_ = unloadPolystrata(e.state.Endpoint)
			}
			failure := s.terminateOwnerProcess(&e.owner, e.ownerPath)
			if failure == nil && removeEngineOwner(e.ownerPath, e.owner) != nil {
				failure = &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.owner_remove_failed")}
			}
			s.mu.Lock()
			if failure != nil {
				e.state.State, e.state.Error = "failed", failure
				s.recordOrphanFromEntryLocked(e, failure)
			} else {
				e.state.State, e.state.Error = "stopped", nil
			}
			s.publishEngineLocked(e)
			s.mu.Unlock()
			return
		case <-ticker.C:
			alive, err := s.ownedTreeAlive(&e.owner, e.ownerPath)
			s.syncEntryPIDSnapshot(e)
			if err != nil {
				s.mu.Lock()
				failure := orphanIdentityError()
				e.state.State, e.state.Error = "orphaned", failure
				s.recordOrphanFromEntryLocked(e, failure)
				if s.engine == e {
					s.engine = nil
				}
				if e.state.ServiceID != "" && s.services[e.state.ServiceID] == e {
					delete(s.services, e.state.ServiceID)
				}
				s.publishEngineLocked(e)
				s.mu.Unlock()
				return
			}
			if !alive {
				_ = s.recordUnexpectedStandaloneExit(e, nil)
				removeErr := removeEngineOwner(e.ownerPath, e.owner)
				s.mu.Lock()
				var failure *ApiError
				if removeErr != nil {
					failure = &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.exited_owner_remove_failed")}
					s.recordOrphanFromEntryLocked(e, failure)
				} else {
					failure = &ApiError{Code: "engine_exited", Message: l10n.TR("core.engine.err.exited")}
				}
				e.state.State, e.state.Error = "failed", failure
				s.publishEngineLocked(e)
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			starting, endpoint, local, family := e.state.State == "starting", e.state.Endpoint, e.state.Local, e.family
			s.mu.Unlock()
			if starting && endpoint != "" && checkEngineHealth(health, endpoint, local, family) {
				s.mu.Lock()
				if e.state.State == "starting" {
					e.wasHealthy, e.state.State = true, "running"
					s.publishEngineLocked(e)
				}
				s.mu.Unlock()
				s.maybeSampleRuntimeMemory(e, &lastMemSample, true)
				continue
			}
			s.maybeSampleRuntimeMemory(e, &lastMemSample, false)
		}
	}
}

func exitNoticePath(workspace string) string {
	if workspace == "" {
		return ""
	}
	return filepath.Join(workspace, "service-exit-notices.json")
}

func (s *Service) exitNoticeFilePathLocked() string { return exitNoticePath(str(workspaceRoot(s.settings))) }

func readExitNoticeLogAndHint(logPath string, maxLines int) ([]string, string) {
	if strings.TrimSpace(logPath) == "" {
		return nil, ""
	}
	rawTail, err := readLogTailWindow(logPath)
	if err != nil || strings.TrimSpace(rawTail) == "" {
		return nil, ""
	}
	cleanLines := extractCleanTailLines(rawTail, maxLines)
	if len(cleanLines) == 0 {
		return nil, ""
	}
	return summarizeLogTailLines(rawTail, maxLines), detectServiceExitHint(cleanLines)
}

func containsASCIIWord(lower, word string) bool {
	for start := 0; ; {
		idx := strings.Index(lower[start:], word)
		if idx < 0 {
			return false
		}
		pos, end := start+idx, start+idx+len(word)
		if (pos == 0 || lower[pos-1] < 'a' || lower[pos-1] > 'z') && (end == len(lower) || lower[end] < 'a' || lower[end] > 'z') {
			return true
		}
		start = pos + 1
	}
}

func isOOMLogLine(lower string) bool {
	if containsAnySub(lower, "out of memory", "outofmemory", "sigkill", "cudamalloc", "cudaerrormemoryallocation",
		"failed to allocate", "can't allocate", "cannot allocate", "insufficient memory", "vk_error_out_of_device_memory") ||
		containsASCIIWord(lower, "oom") {
		return true
	}
	return strings.Contains(lower, "metal") &&
		((strings.Contains(lower, "failed") && containsAnySub(lower, "buffer", "alloc", "memory")) ||
			(strings.Contains(lower, "attempting to allocate") && strings.Contains(lower, "maximum allowed")))
}

func isPortInUseLogLine(lower string) bool {
	return containsAnySub(lower, "address already in use", "only one usage of each socket address") ||
		containsASCIIWord(lower, "eaddrinuse") || containsASCIIWord(lower, "wsaeaddrinuse")
}

func detectServiceExitHint(lines []string) string {
	for _, line := range lines {
		if isOOMLogLine(strings.ToLower(line)) {
			return ExitHintOOM
		}
	}
	for _, line := range lines {
		if isPortInUseLogLine(strings.ToLower(line)) {
			return ExitHintPortInUse
		}
	}
	return ""
}

func writeExitNoticesFile(path string, notices []ServiceExitNotice) error {
	if path == "" {
		return nil
	}
	if len(notices) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	raw, err := json.MarshalIndent(notices, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomicPath(path, raw, 0o700, 0)
}

func parseExitNoticesBytes(raw []byte) []ServiceExitNotice {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var list []ServiceExitNotice
	if json.Unmarshal(trimmed, &list) != nil {
		return nil
	}
	out := make([]ServiceExitNotice, 0, len(list))
	for _, item := range list {
		if item.ID == "" || item.Dismissed {
			continue
		}
		if len(item.LogTail) > 0 {
			item.LogTail = summarizeLogTailLines(strings.Join(item.LogTail, "\n"), exitNoticeLogTailLines)
		}
		out = append(out, item)
	}
	return out
}

func (s *Service) ensureExitNoticesLoadedLocked() {
	if s.exitNoticesLoaded {
		return
	}
	if w := str(workspaceRoot(s.settings)); w != "" {
		if raw, err := os.ReadFile(exitNoticePath(w)); err == nil {
			s.exitNotices = parseExitNoticesBytes(raw)
		}
	}
	s.exitNoticesLoaded = true
}

func (s *Service) appendExitNoticeLocked(workspace string, notice ServiceExitNotice) error {
	s.ensureExitNoticesLoadedLocked()
	updated := make([]ServiceExitNotice, 0, len(s.exitNotices)+1)
	updated = append(updated, clone(notice))
	for _, existing := range s.exitNotices {
		if existing.ID != notice.ID {
			updated = append(updated, existing)
		}
	}
	s.exitNotices, s.exitNoticesLoaded = updated, true
	if workspace == "" {
		return nil
	}
	return writeExitNoticesFile(exitNoticePath(workspace), updated)
}

func newServiceExitNotice(n ServiceExitNotice, fallbackModel, fallbackEngine, endpoint string) ServiceExitNotice {
	n.ID, n.Model, n.Engine = uuid(), cmp.Or(n.Model, fallbackModel), cmp.Or(n.Engine, fallbackEngine)
	if n.Port <= 0 {
		n.Port = portFromEndpoint(endpoint)
	}
	n.GPULayers, n.Threads, n.ExtraArgs = cloneValPtr(n.GPULayers), cloneValPtr(n.Threads), append([]string(nil), n.ExtraArgs...)
	n.LogTail, n.Hint = readExitNoticeLogAndHint(n.LogPath, exitNoticeLogTailLines)
	return n
}

func (s *Service) recordExitedWhileAway(workspace string, owner engineOwner) error {
	logPath := ""
	if owner.LogFile != "" {
		logPath = filepath.Join(workspace, "logs", owner.LogFile)
	}
	notice := newServiceExitNotice(ServiceExitNotice{
		ServiceID: owner.ServiceID, Model: owner.ModelName, Engine: owner.Engine,
		Port: owner.Port, RequestedPort: owner.RequestedPort, LANAccess: owner.LANAccess,
		ContextSize: owner.ContextSize, GPULayers: owner.GPULayers, Threads: owner.Threads,
		ExtraArgs: owner.ExtraArgs, LogPath: logPath, DetectedAt: now(), WhileAway: true,
	}, owner.Model, owner.Family, owner.Endpoint)
	s.mu.Lock()
	err := s.appendExitNoticeLocked(workspace, notice)
	if err == nil {
		s.Bus.Publish("service.exited", map[string]any{"notice": clone(notice)})
	}
	s.mu.Unlock()
	return err
}

func (s *Service) recordUnexpectedStandaloneExit(e *engineEntry, exitCode *int) error {
	if normalizeEngineOrigin(e.state.Origin) != EngineOriginStandalone {
		return nil
	}
	notice := newServiceExitNotice(ServiceExitNotice{
		ServiceID: e.state.ServiceID, PresetName: e.state.PresetName, Model: e.state.ModelName, Engine: e.state.EngineName,
		Port: e.state.Port, RequestedPort: e.state.RequestedPort, LANAccess: e.state.LANAccess,
		ContextSize: e.state.ContextSize, GPULayers: e.state.GPULayers, Threads: e.state.Threads,
		ExtraArgs: e.state.ExtraArgs, LogPath: e.state.LogPath, ExitedAt: now(), ExitCode: cloneValPtr(exitCode),
	}, e.state.Model, e.state.Family, e.state.Endpoint)
	s.mu.Lock()
	persistErr := s.appendExitNoticeLocked(str(workspaceRoot(s.settings)), notice)
	s.Bus.Publish("service.exited", map[string]any{"notice": clone(notice)})
	s.mu.Unlock()
	return persistErr
}

func (s *Service) clearExitNoticesForServiceLocked(serviceID, model, engine string) {
	s.ensureExitNoticesLoadedLocked()
	if len(s.exitNotices) == 0 {
		return
	}
	remaining := make([]ServiceExitNotice, 0, len(s.exitNotices))
	for _, n := range s.exitNotices {
		if (serviceID != "" && n.ServiceID == serviceID) || (model != "" && engine != "" && n.Model == model && n.Engine == engine) {
			continue
		}
		remaining = append(remaining, n)
	}
	if len(remaining) == len(s.exitNotices) {
		return
	}
	s.exitNotices = remaining
	if path := s.exitNoticeFilePathLocked(); path != "" {
		_ = writeExitNoticesFile(path, remaining)
	}
}

func (s *Service) ExitedServiceNotices() []ServiceExitNotice {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureExitNoticesLoadedLocked()
	if len(s.exitNotices) == 0 {
		return []ServiceExitNotice{}
	}
	return clone(s.exitNotices)
}

func (s *Service) DismissExitedServiceNoticeByID(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureExitNoticesLoadedLocked()
	remaining := make([]ServiceExitNotice, 0, len(s.exitNotices))
	for _, n := range s.exitNotices {
		if n.ID != id {
			remaining = append(remaining, n)
		}
	}
	if path := s.exitNoticeFilePathLocked(); path != "" {
		if err := writeExitNoticesFile(path, remaining); err != nil {
			return err
		}
	}
	s.exitNotices = remaining
	s.Bus.Publish("service.exit_notice_cleared", map[string]any{"id": id})
	return nil
}

func (s *Service) DismissExitedServiceNotice() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exitNotices, s.exitNoticesLoaded = nil, true
	if path := s.exitNoticeFilePathLocked(); path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	s.Bus.Publish("service.exit_notice_cleared", map[string]any{})
	return nil
}
