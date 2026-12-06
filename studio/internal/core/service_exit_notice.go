package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const (
	exitNoticeLogTailLines = 12
	ExitHintOOM            = "oom"
	ExitHintPortInUse      = "port_in_use"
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

func exitNoticePath(workspace string) string {
	if workspace == "" {
		return ""
	}
	return filepath.Join(workspace, "service-exit-notices.json")
}

func (s *Service) exitNoticeFilePathLocked() string {
	w := workspaceRoot(s.settings)
	if w == nil || *w == "" {
		return ""
	}
	return exitNoticePath(*w)
}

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
	for idx := strings.Index(lower, word); idx >= 0; {
		beforeOK := idx == 0 || (lower[idx-1] < 'a' || lower[idx-1] > 'z')
		end := idx + len(word)
		afterOK := end == len(lower) || (lower[end] < 'a' || lower[end] > 'z')
		if beforeOK && afterOK {
			return true
		}
		next := strings.Index(lower[idx+1:], word)
		if next < 0 {
			break
		}
		idx += 1 + next
	}
	return false
}

func isOOMLogLine(lower string) bool {
	switch {
	case strings.Contains(lower, "out of memory"),
		strings.Contains(lower, "outofmemory"),
		containsASCIIWord(lower, "oom"),
		strings.Contains(lower, "sigkill"),
		strings.Contains(lower, "cudamalloc"),
		strings.Contains(lower, "cudaerrormemoryallocation"),
		strings.Contains(lower, "failed to allocate"),
		strings.Contains(lower, "can't allocate"),
		strings.Contains(lower, "cannot allocate"),
		strings.Contains(lower, "insufficient memory"),
		strings.Contains(lower, "vk_error_out_of_device_memory"):
		return true
	case strings.Contains(lower, "metal") &&
		strings.Contains(lower, "failed") &&
		(strings.Contains(lower, "buffer") || strings.Contains(lower, "alloc") || strings.Contains(lower, "memory")):
		return true
	case strings.Contains(lower, "metal") &&
		strings.Contains(lower, "attempting to allocate") &&
		strings.Contains(lower, "maximum allowed"):
		return true
	}
	return false
}

func isPortInUseLogLine(lower string) bool {
	return strings.Contains(lower, "address already in use") ||
		strings.Contains(lower, "only one usage of each socket address") ||
		containsASCIIWord(lower, "eaddrinuse") ||
		containsASCIIWord(lower, "wsaeaddrinuse")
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

func readExitNoticesFromWorkspace(workspace string) []ServiceExitNotice {
	if workspace == "" {
		return nil
	}
	raw, err := os.ReadFile(exitNoticePath(workspace))
	if err != nil {
		return nil
	}
	return parseExitNoticesBytes(raw)
}

func (s *Service) ensureExitNoticesLoadedLocked() {
	if s.exitNoticesLoaded {
		return
	}
	if w := workspaceRoot(s.settings); w != nil && *w != "" {
		s.exitNotices = readExitNoticesFromWorkspace(*w)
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
	s.exitNotices = updated
	s.exitNoticesLoaded = true
	if workspace == "" {
		return nil
	}
	return writeExitNoticesFile(exitNoticePath(workspace), updated)
}

func newServiceExitNotice(n ServiceExitNotice, fallbackModel, fallbackEngine, endpoint string) ServiceExitNotice {
	n.ID = uuid()
	if n.Model == "" {
		n.Model = fallbackModel
	}
	if n.Engine == "" {
		n.Engine = fallbackEngine
	}
	if n.Port <= 0 {
		n.Port = portFromEndpoint(endpoint)
	}
	n.GPULayers = cloneValPtr(n.GPULayers)
	n.Threads = cloneValPtr(n.Threads)
	n.ExtraArgs = append([]string(nil), n.ExtraArgs...)
	n.LogTail, n.Hint = readExitNoticeLogAndHint(n.LogPath, exitNoticeLogTailLines)
	return n
}

func (s *Service) recordExitedWhileAwayLocked(workspace string, owner engineOwner) error {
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
	if err := s.appendExitNoticeLocked(workspace, notice); err != nil {
		return err
	}
	s.Bus.Publish("service.exited", map[string]any{"notice": clone(notice)})
	return nil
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
	workspace := ""
	if w := workspaceRoot(s.settings); w != nil {
		workspace = *w
	}
	persistErr := s.appendExitNoticeLocked(workspace, notice)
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
	s.exitNotices = nil
	s.exitNoticesLoaded = true
	if path := s.exitNoticeFilePathLocked(); path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	s.Bus.Publish("service.exit_notice_cleared", map[string]any{})
	return nil
}
