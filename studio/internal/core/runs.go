package core

import (
	"context"
	"net/url"
	"path/filepath"
	"strconv"
)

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
	entries := []*runEntry{}
	seen, bundles := map[string]bool{}, map[string]bool{}
	for _, path := range req.ConfigPaths {
		config, root, bundle, e := readConfig(path)
		if e != nil {
			return nil, Err("invalid_request")
		}
		root, e = Resolve(*results, root)
		if e != nil {
			return nil, Conflict("output_root_outside_results")
		}
		if seen[config] || bundles[bundle] {
			return nil, Err("invalid_request")
		}
		seen[config] = true
		bundles[bundle] = true
		mode := readConfigReasoning(config)
		entries = append(entries, &runEntry{Task: RunTask{TaskId: uuid(), Kind: "run", State: "starting", Queued: true, ConfigPath: &config, Bundle: &bundle, ReasoningMode: mode, CreatedAt: now()}, root: root, binary: *p.Path, args: []string{"run", "--config", config}, Resources: []ResourceSample{}, initialExclusivity: normalizeInitialExclusivity(req.InitialExclusivity)})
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
	out := []RunTask{}
	for _, t := range entries {
		s.runs = append(s.runs, t)
		s.state(t)
		out = append(out, clone(t.Task))
	}
	s.signal()
	return out, nil
}

func (s *Service) Resume(req ResumeRunRequest) (RunTask, *ApiError) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if req.FromRun == "" || (req.EndpointUrl == nil) != (req.ServerPid == nil) || (req.ServerPid != nil && *req.ServerPid <= 0) {
		return RunTask{}, Err("invalid_request")
	}
	if req.EndpointUrl != nil {
		u, e := url.Parse(*req.EndpointUrl)
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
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
		probeEndpoint = *req.EndpointUrl
		probePID = int(*req.ServerPid)
	}
	mode := readFrozenReasoning(path)
	t := &runEntry{Task: RunTask{TaskId: uuid(), Kind: "resume", State: "starting", Queued: true, ResumeFrom: &path, Bundle: found.Bundle, ReasoningMode: mode, CreatedAt: now()}, root: filepath.Dir(path), binary: *p.Path, args: args, Resources: []ResourceSample{}, probeEndpoint: probeEndpoint, probePID: probePID}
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
	s.runs = append(s.runs, t)
	s.state(t)
	s.signal()
	return clone(t.Task), nil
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
		out = append(out, cloneRunTask(s.runs[i].Task))
	}
	return out
}

func (s *Service) RunDetail(id string) (RunTaskDetail, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.runs {
		if t.Task.TaskId == id {
			return cloneRunTaskDetail(RunTaskDetail{t.Task, t.Progress, t.Resources}), nil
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
			t.Task.State = "cancelled"
			t.Task.Queued = false
			t.Task.FinishedAt = ptr(now())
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
				next.Task.Queued = false
				next.Task.StartedAt = ptr(now())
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
