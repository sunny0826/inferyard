package core

import (
	"context"
	"inferyard/studio/internal/evidence"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const studioDirtyRecoveryNote = "studio_replaced_service_process"

type runEntry struct {
	Task               RunTask
	Progress           *RunProgress
	Resources          []ResourceSample
	root               string
	args               []string
	binary             string
	cancel             context.CancelFunc
	recordRoot         string
	commandActive      bool
	local              *candidateRunState
	initialExclusivity string
	probeEndpoint      string
	probePID           int
}

func (s *Service) enqueueRunsLocked(entries []*runEntry) []RunTask {
	out := make([]RunTask, 0, len(entries))
	for _, t := range entries {
		s.runs = append(s.runs, t)
		s.state(t)
		out = append(out, clone(t.Task))
	}
	s.signal()
	return out
}

func (s *Service) StartRuns(req StartRunsRequest) ([]RunTask, *ApiError) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if len(req.ConfigPaths) < 1 || (len(req.ConfigPaths) == 1 && (req.AllowSingleBundle == nil || !*req.AllowSingleBundle)) {
		return nil, Err("invalid_request")
	}
	u := s.userSettings()
	results := s.resultsRoot(u)
	if results == nil {
		return nil, Conflict("settings_incomplete")
	}
	p := s.probe(u)
	if p.Status != "ok" {
		return nil, cliProbeError(p)
	}
	entries := make([]*runEntry, 0, len(req.ConfigPaths))
	seen, bundles := map[string]bool{}, map[string]bool{}
	for _, path := range req.ConfigPaths {
		config, root, bundle, e := readConfig(path)
		if e != nil {
			return nil, Err("invalid_request")
		}
		if root, e = Resolve(*results, root); e != nil {
			return nil, Conflict("output_root_outside_results")
		}
		if seen[config] || bundles[bundle] {
			return nil, Err("invalid_request")
		}
		seen[config], bundles[bundle] = true, true
		entries = append(entries, &runEntry{
			Task: RunTask{TaskId: uuid(), Kind: "run", State: "starting", Queued: true, ConfigPath: &config, Bundle: &bundle, ReasoningMode: readConfigReasoning(config), CreatedAt: now()},
			root: root, binary: *p.Path, args: []string{"run", "--config", config}, Resources: []ResourceSample{},
			initialExclusivity: normalizeInitialExclusivity(req.InitialExclusivity),
		})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.admitRunLocked(); e != nil {
		return nil, e
	}
	for _, t := range s.runs {
		if !terminal(t.Task.State) && seen[str(t.Task.ConfigPath)] {
			return nil, Conflict("queue_duplicate")
		}
	}
	return s.enqueueRunsLocked(entries), nil
}

func (s *Service) Resume(req ResumeRunRequest) (RunTask, *ApiError) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if req.FromRun == "" || (req.EndpointUrl == nil) != (req.ServerPid == nil) || (req.ServerPid != nil && *req.ServerPid <= 0) {
		return RunTask{}, Err("invalid_request")
	}
	if req.EndpointUrl != nil {
		if u, e := url.Parse(*req.EndpointUrl); e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return RunTask{}, Err("invalid_request")
		}
	}
	u := s.userSettings()
	results := s.resultsRoot(u)
	if results == nil {
		return RunTask{}, Conflict("settings_incomplete")
	}
	path, e := Resolve(*results, req.FromRun)
	if e != nil {
		return RunTask{}, Err("invalid_request")
	}
	found, err := s.inspectRunForResume(u, path)
	if err != nil {
		return RunTask{}, err
	}
	if !found.Resumable {
		return RunTask{}, Conflict("not_resumable")
	}
	p := s.probe(u)
	if p.Status != "ok" {
		return RunTask{}, cliProbeError(p)
	}
	args := []string{"resume", "--from-run", path}
	var probeEndpoint string
	var probePID int
	if req.EndpointUrl != nil {
		args = append(args, "--endpoint-url", *req.EndpointUrl, "--server-pid", strconv.FormatInt(*req.ServerPid, 10))
		probeEndpoint, probePID = *req.EndpointUrl, int(*req.ServerPid)
	}
	t := &runEntry{
		Task: RunTask{TaskId: uuid(), Kind: "resume", State: "starting", Queued: true, ResumeFrom: &path, Bundle: found.Bundle, ReasoningMode: readFrozenReasoning(path), CreatedAt: now()},
		root: filepath.Dir(path), binary: *p.Path, args: args, Resources: []ResourceSample{}, probeEndpoint: probeEndpoint, probePID: probePID,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.admitRunLocked(); e != nil {
		return RunTask{}, e
	}
	for _, old := range s.runs {
		if !terminal(old.Task.State) && str(old.Task.ResumeFrom) == path {
			return RunTask{}, Conflict("queue_duplicate")
		}
	}
	return s.enqueueRunsLocked([]*runEntry{t})[0], nil
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) state(t *runEntry) {
	if t.Task.ContextSpeed != nil {
		if err := saveSpeedTask(t.recordRoot, t.Task); err != nil {
			t.Task.Error = Err("task_record_write_failed")
		}
	}
	_ = s.Bus.Publish("run.state", map[string]any{"task": t.Task})
}

func (s *Service) RunTasks() []RunTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RunTask, 0, len(s.runs))
	for i := len(s.runs) - 1; i >= 0; i-- {
		out = append(out, clone(s.runs[i].Task))
	}
	return out
}

func (s *Service) RunDetail(id string) (RunTaskDetail, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.runs {
		if t.Task.TaskId == id {
			return clone(RunTaskDetail{t.Task, t.Progress, t.Resources}), nil
		}
	}
	return RunTaskDetail{}, Err("not_found")
}

func (s *Service) CancelRun(id string) (RunTask, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.runs {
		if t.Task.TaskId != id {
			continue
		}
		if terminal(t.Task.State) {
			return RunTask{}, Conflict("invalid_state")
		}
		if t.Task.Queued {
			t.Task.State, t.Task.Queued, t.Task.FinishedAt = "cancelled", false, ptr(now())
		} else {
			t.Task.State = "cancelling"
			if t.cancel != nil {
				t.cancel()
			}
		}
		s.state(t)
		return clone(t.Task), nil
	}
	return RunTask{}, Err("not_found")
}

func (s *Service) runQueue() {
	defer close(s.queueDone)
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		}
		for {
			s.mu.Lock()
			if s.closing {
				s.mu.Unlock()
				return
			}
			var next *runEntry
			for _, t := range s.runs {
				if t.Task.Queued {
					next = t
					break
				}
			}
			if next != nil {
				next.Task.Queued, next.Task.StartedAt = false, ptr(now())
				s.state(next)
			}
			s.mu.Unlock()
			if next == nil {
				break
			}
			s.executeRun(next)
		}
	}
}

func (s *Service) executeRun(t *runEntry) {
	if t.Task.ContextSpeed != nil {
		s.executeContextSpeed(t)
		return
	}
	s.executeStandardRun(t)
}

func (s *Service) resolveHostStatePath() (string, error) {
	if s.hostStatePath != "" {
		return s.hostStatePath, nil
	}
	return evidence.HostStatePath()
}

func (s *Service) withDirtyRecoveryArgs(args []string, newPID, newStartTicks int64) []string {
	if newPID <= 0 || newStartTicks <= 0 || slices.Contains(args, "--recovery-confirm") {
		return args
	}
	host, err := s.resolveHostStatePath()
	if err != nil || host == "" {
		return args
	}
	dirty, err := evidence.ReadDirtyState(host)
	if err != nil || dirty == nil || dirty.DirtyToken == "" || dirty.ServerPID <= 0 || dirty.ProcessStartTicks <= 0 {
		return args
	}
	checkStale := func(pid, ticks int64) bool {
		if newPID == pid && newStartTicks == ticks {
			return false
		}
		alive, err := s.sameEngineProcess(engineProcessIdentity{PID: pid, StartTicks: ticks})
		return err == nil && !alive
	}
	if !checkStale(dirty.ServerPID, dirty.ProcessStartTicks) {
		return args
	}
	for _, proc := range dirty.LocalProcesses {
		if !checkStale(proc.PID, proc.StartTicks) {
			return args
		}
	}
	return append(slices.Clone(args), "--recovery-confirm", dirty.DirtyToken, "--recovery-note", studioDirtyRecoveryNote)
}

func (s *Service) executionArgsWithRecovery(t *runEntry) []string {
	if t == nil || len(t.args) == 0 {
		return nil
	}
	if t.local != nil && t.local.bound != nil {
		return s.withDirtyRecoveryArgs(t.args, t.local.bound.Pid, t.local.bound.StartTicks)
	}
	if t.Task.ConfigPath != nil && *t.Task.ConfigPath != "" {
		if _, _, _, pid, ticks, err := readConfigWithEndpoint(*t.Task.ConfigPath); err == nil {
			if alive, checkErr := s.sameEngineProcess(engineProcessIdentity{PID: pid, StartTicks: ticks}); checkErr == nil && alive {
				return s.withDirtyRecoveryArgs(t.args, pid, ticks)
			}
		}
		return t.args
	}
	if t.Task.Kind == "resume" {
		for i := 0; i+1 < len(t.args); i++ {
			if t.args[i] == "--server-pid" {
				if pid, err := strconv.ParseInt(t.args[i+1], 10, 64); err == nil && pid > 0 {
					if ticks, tickErr := s.processTicks(pid); tickErr == nil && ticks > 0 {
						return s.withDirtyRecoveryArgs(t.args, pid, ticks)
					}
				}
				break
			}
		}
	}
	return t.args
}

func (s *Service) inspectRunForResume(u UserSettings, path string) (RunSummary, *ApiError) {
	results := s.resultsRoot(u)
	if results == nil {
		return RunSummary{}, Conflict("settings_incomplete")
	}
	if _, e := os.Stat(*results); e != nil {
		if os.IsNotExist(e) {
			return RunSummary{}, Err("not_found")
		}
		return RunSummary{}, Err("internal_error")
	}
	scanRoot, err := canonical(*results)
	if err != nil {
		return RunSummary{}, Err("internal_error")
	}
	host, err := s.resolveHostStatePath()
	if err != nil {
		return RunSummary{}, Err("internal_error")
	}
	dirtyRunID, err := readHostDirtyRunID(host)
	if err != nil {
		return RunSummary{}, Err("internal_error")
	}
	rel, err := filepath.Rel(scanRoot, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return RunSummary{}, Err("not_found")
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur, batchDir := scanRoot, ""
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, lErr := os.Lstat(cur)
		if lErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if lErr != nil && !os.IsNotExist(lErr) {
				return RunSummary{}, Err("internal_error")
			}
			return RunSummary{}, Err("not_found")
		}
		if batchDir == "" && i < len(parts)-1 {
			if _, e := os.Lstat(filepath.Join(cur, "inputs.json")); !os.IsNotExist(e) {
				return RunSummary{}, Err("not_found")
			}
			if _, e := os.Lstat(filepath.Join(cur, "batch.json")); !os.IsNotExist(e) {
				if _, e := evidence.ReadRegularJSONObject(filepath.Join(cur, "batch.json")); e != nil || i+1 >= len(parts) || parts[i+1] != "runs" {
					return RunSummary{}, Err("not_found")
				}
				batchDir = cur
			}
		}
	}
	if batchDir == "" {
		entry, ok := s.scanRunCached(path, "")
		if !ok || entry.isContextSpeed {
			return RunSummary{}, Err("not_found")
		}
		v := entry.baseSummary
		v.Status = evidence.RunStatus(v.Sealed, str(v.Completeness), str(v.StopReason), dirtyRunID != "" && entry.id == dirtyRunID)
		return v, nil
	}
	if evidence.IsContextSpeedBatch(batchDir) {
		return RunSummary{}, Err("not_found")
	}
	var batchRuns []cachedRunScan
	var walkBatch func(string)
	walkBatch = func(dir string) {
		info, lErr := os.Lstat(dir)
		if lErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return
		}
		if _, e := os.Lstat(filepath.Join(dir, "inputs.json")); !os.IsNotExist(e) {
			if entry, ok := s.scanRunCached(dir, batchDir); ok {
				batchRuns = append(batchRuns, entry)
			}
			return
		}
		if _, e := os.Lstat(filepath.Join(dir, "batch.json")); !os.IsNotExist(e) {
			return
		}
		if entries, e := os.ReadDir(dir); e == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					walkBatch(filepath.Join(dir, entry.Name()))
				}
			}
		}
	}
	walkBatch(filepath.Join(batchDir, "runs"))
	summaries := make([]RunSummary, 0, len(batchRuns))
	validRuns := make([]cachedRunScan, 0, len(batchRuns))
	for _, r := range batchRuns {
		if r.isContextSpeed {
			continue
		}
		v := r.baseSummary
		v.Status = evidence.RunStatus(v.Sealed, str(v.Completeness), str(v.StopReason), dirtyRunID != "" && r.id == dirtyRunID)
		summaries = append(summaries, v)
		validRuns = append(validRuns, r)
	}
	markResumableCached(summaries, validRuns)
	for _, r := range summaries {
		if r.Path == path {
			return r, nil
		}
	}
	return RunSummary{}, Err("not_found")
}
