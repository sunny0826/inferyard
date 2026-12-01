package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"strings"
)

// RemoteCandidateBenchmarkRequest launches 1–2 standard evaluation bundles on a remote node.
type RemoteCandidateBenchmarkRequest struct {
	ModelName          string   `json:"model_name"`
	EngineName         string   `json:"engine_name"`
	Bundles            []string `json:"bundles"`
	ContextSize        int64    `json:"context_size,omitempty"`
	ReasoningMode      string   `json:"reasoning_mode,omitempty"`
	ReuseServiceID     string   `json:"reuse_service_id,omitempty"`
	InitialExclusivity string   `json:"initial_exclusivity,omitempty"`
}

func decodeRemoteJob(raw json.RawMessage) (RemoteNodeJob, error) {
	task, err := decodeRemoteTask(raw)
	if err != nil {
		return RemoteNodeJob{}, err
	}
	record, err := decodeRemoteRecord(raw, []string{"job", "task"})
	if err != nil {
		return RemoteNodeJob{Task: task}, nil
	}
	job := RemoteNodeJob{Task: task}
	if repID, ok := record["remote_report_id"].(string); ok {
		job.RemoteReportID = strings.TrimSpace(repID)
	}
	if result, ok := record["result"].(map[string]any); ok {
		job.Completeness, _ = result["completeness"].(string)
	}
	if rawProg, ok := record["progress"]; ok && rawProg != nil {
		if encoded, err := json.Marshal(rawProg); err == nil {
			var prog RunProgress
			if json.Unmarshal(encoded, &prog) == nil {
				job.Progress = &prog
			}
		}
	}
	if rawRes, ok := record["resources"]; ok && rawRes != nil {
		if encoded, err := json.Marshal(rawRes); err == nil {
			var pts []ResourceSample
			if json.Unmarshal(encoded, &pts) == nil && len(pts) > 0 {
				job.Resources = appendResources(nil, pts)
			}
		}
	}
	normalizeRemoteLiveJobState(&job)
	return job, nil
}

func normalizeRemoteLiveJobState(job *RemoteNodeJob) {
	if job == nil || job.Task.Queued || job.Task.State != "starting" || job.Task.PreparationStage != "" {
		return
	}
	if job.Progress != nil && (job.Progress.Done > 0 || job.Progress.CurrentCaseId != nil) {
		job.Task.State = "running"
	}
}

func decodeRemoteJobs(raw json.RawMessage) ([]RemoteNodeJob, error) {
	var records []json.RawMessage
	if json.Unmarshal(raw, &records) != nil {
		var envelope struct {
			Jobs  []json.RawMessage `json:"jobs"`
			Tasks []json.RawMessage `json:"tasks"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, err
		}
		records = envelope.Jobs
		if records == nil {
			records = envelope.Tasks
		}
	}
	if records == nil {
		return nil, errors.New("invalid remote job list")
	}
	out := make([]RemoteNodeJob, 0, len(records))
	for _, item := range records {
		job, err := decodeRemoteJob(item)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, nil
}

func (s *Service) hasCachedRemoteReport(nodeID, remoteReportID string) bool {
	dir, err := s.remoteReportDir(nodeID, remoteReportID, false)
	if err != nil || dir == "" {
		return false
	}
	info, statErr := os.Stat(filepath.Join(dir, "studio.json"))
	return statErr == nil && !info.IsDir()
}

func (s *Service) remoteSpeedCachePath(nodeID, taskID string, createDir bool) (string, *ApiError) {
	if !validNodeID(nodeID) || !validRemoteCacheID(taskID) || s.settingsPath == "" {
		return "", Err("invalid_request")
	}
	root := filepath.Join(filepath.Dir(s.settingsPath), "remote_speed")
	dir, err := Resolve(root, nodeID)
	if err != nil {
		return "", Err("invalid_request")
	}
	if createDir {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", Err("internal_error")
		}
	}
	filePath, err := Resolve(dir, taskID+".json")
	if err != nil {
		return "", Err("invalid_request")
	}
	return filePath, nil
}

// NodeRunDetail returns live or completed task detail (including Progress & Resources) for local or remote.
func (s *Service) NodeRunDetail(nodeID, taskID string) (RunTaskDetail, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.RunDetail(taskID)
	}
	if s.nodes == nil || !validNodeID(nodeID) || strings.TrimSpace(taskID) == "" {
		return RunTaskDetail{}, Err("invalid_request")
	}
	runtime := s.nodes.runtime(nodeID)
	if runtime == nil {
		return RunTaskDetail{}, Err("not_found")
	}
	runtime.mu.RLock()
	defer runtime.mu.RUnlock()
	for _, job := range runtime.Jobs {
		if job.Task.TaskId == taskID {
			return RunTaskDetail{
				Task:      cloneRunTask(job.Task),
				Progress:  cloneRunProgress(job.Progress),
				Resources: cloneResourceSamples(job.Resources),
			}, nil
		}
	}
	return RunTaskDetail{}, Err("not_found")
}

// StartNodeCandidateBenchmark launches 1–2 standard benchmark bundles on a paired remote node.
func (s *Service) StartNodeCandidateBenchmark(ctx context.Context, nodeID string, req RemoteCandidateBenchmarkRequest) (RunTask, *ApiError) {
	if s.nodes == nil || !validNodeID(nodeID) || len(req.Bundles) < 1 {
		return RunTask{}, Err("invalid_request")
	}
	if apiErr := s.nodeSweepGuard(ctx, nodeID); apiErr != nil {
		return RunTask{}, apiErr
	}
	seen := map[string]bool{}
	bundles := make([]string, 0, len(req.Bundles))
	for _, b := range req.Bundles {
		trimmed := strings.TrimSpace(b)
		if !ValidDownloadName(trimmed) || seen[trimmed] {
			return RunTask{}, Err("invalid_request")
		}
		seen[trimmed] = true
		bundles = append(bundles, trimmed)
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return RunTask{}, apiErr
	}
	ctxSize := req.ContextSize
	if ctxSize <= 0 {
		ctxSize = 8192
	}
	modelPath, modelName, enginePath, engineName, family, installation, receipt, apiErr := resolveRemoteServiceAssets(snap, StandaloneStartRequest{
		Model:       req.ModelName,
		Engine:      req.EngineName,
		ContextSize: ctxSize,
	})
	if apiErr != nil {
		return RunTask{}, apiErr
	}

	u := s.userSettings()
	mode := strings.TrimSpace(req.ReasoningMode)
	if mode == "" {
		mode = strings.TrimSpace(u.ReasoningMode)
	}

	params := map[string]any{
		"action":      "candidate_run",
		"model_path":  modelPath,
		"model_name":  modelName,
		"engine_path": enginePath,
		"engine_name": engineName,
		"bundles":     bundles,
	}
	if req.ContextSize > 0 {
		params["context_size"] = req.ContextSize
	}
	if family != "" {
		params["engine_family"] = family
	}
	if strings.TrimSpace(req.ReuseServiceID) == "" {
		if backend := DetectEngineBackend(family, enginePath, engineName, "", "", strings.TrimSpace(snap.Record.Platform), false); backend != "" {
			params["backend"] = backend
		}
	}
	if installation != "" {
		params["installation"] = installation
	}
	if receipt != "" {
		params["runtime_receipt"] = receipt
	}
	if mode != "" {
		params["reasoning_mode"] = mode
	}
	if sid := strings.TrimSpace(req.ReuseServiceID); sid != "" {
		params["reuse_service_id"] = sid
	}
	if excl := strings.TrimSpace(req.InitialExclusivity); excl != "" {
		params["initial_exclusivity"] = excl
	}

	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodJobStart, params, &raw); err != nil {
		return RunTask{}, err
	}
	job, err := decodeRemoteJob(raw)
	if err != nil || job.Task.TaskId == "" {
		return RunTask{}, Err("remote_rpc_failed")
	}
	if runtime := s.nodes.runtime(nodeID); runtime != nil {
		runtime.mu.Lock()
		upsertRemoteJob(runtime, job)
		runtime.mu.Unlock()
	}
	s.Bus.Publish("node.job.updated", map[string]any{"node_id": nodeID, "job": job.Task})
	return job.Task, nil
}

// StartNodeContextSpeed launches a context-speed.v1 benchmark on local or a paired remote node.
func (s *Service) StartNodeContextSpeed(ctx context.Context, nodeID string, req StartContextSpeedRequest) (RunTask, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.StartContextSpeed(req)
	}
	if s.nodes == nil || !validNodeID(nodeID) || strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.Engine) == "" || !inferyard.ValidContextSpeedContext(req.Context) {
		return RunTask{}, Err("invalid_request")
	}
	if apiErr := s.nodeSweepGuard(ctx, nodeID); apiErr != nil {
		return RunTask{}, apiErr
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return RunTask{}, apiErr
	}
	modelPath, modelName, enginePath, engineName, _, installation, receipt, apiErr := resolveRemoteServiceAssets(snap, StandaloneStartRequest{
		Model:       req.Model,
		Engine:      req.Engine,
		ContextSize: int64(req.Context),
	})
	if apiErr != nil {
		return RunTask{}, apiErr
	}
	if installation != "" || strings.HasSuffix(strings.ToLower(enginePath), "installation.json") {
		return RunTask{}, Err("local_engine_context_speed_unsupported")
	}
	params := map[string]any{
		"action":       "context_speed",
		"model_path":   modelPath,
		"model_name":   modelName,
		"engine_path":  enginePath,
		"engine_name":  engineName,
		"context_size": req.Context,
	}
	if receipt != "" {
		params["runtime_receipt"] = receipt
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodJobStart, params, &raw); err != nil {
		return RunTask{}, err
	}
	job, err := decodeRemoteJob(raw)
	if err != nil || job.Task.TaskId == "" {
		return RunTask{}, Err("remote_rpc_failed")
	}
	if runtime := s.nodes.runtime(nodeID); runtime != nil {
		runtime.mu.Lock()
		upsertRemoteJob(runtime, job)
		runtime.mu.Unlock()
	}
	s.Bus.Publish("node.job.updated", map[string]any{"node_id": nodeID, "job": job.Task})
	return job.Task, nil
}

// ReadNodeContextSpeed reads a completed context-speed.v1 result from local cache or remote RPC.
func (s *Service) ReadNodeContextSpeed(ctx context.Context, nodeID, taskID string) (inferyard.ContextSpeedResult, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.ReadContextSpeed(ctx, taskID)
	}
	cacheFile, apiErr := s.remoteSpeedCachePath(nodeID, taskID, false)
	if apiErr != nil {
		return inferyard.ContextSpeedResult{}, apiErr
	}
	if cachedRaw, err := os.ReadFile(cacheFile); err == nil {
		if parsed, parseErr := inferyard.ParseContextSpeedDocument(cachedRaw); parseErr == nil {
			return parsed, nil
		}
	}
	if s.nodes == nil {
		return inferyard.ContextSpeedResult{}, Err("not_found")
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodJobSpeedResult, map[string]any{"job_id": taskID}, &raw); err != nil {
		return inferyard.ContextSpeedResult{}, err
	}
	parsed, parseErr := inferyard.ParseContextSpeedDocument(raw)
	if parseErr != nil {
		return inferyard.ContextSpeedResult{}, Err("context_speed_unreadable")
	}
	if writePath, dirErr := s.remoteSpeedCachePath(nodeID, taskID, true); dirErr == nil {
		_ = writeRemoteCacheFile(filepath.Dir(writePath), filepath.Base(writePath), append(raw, '\n'))
	}
	return parsed, nil
}
