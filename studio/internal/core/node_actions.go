package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	goruntime "runtime"
	"strings"
	"time"
)

func (m *NodeManager) peer(nodeID string) (remote.NodePeer, *ApiError) {
	if !validNodeID(nodeID) {
		return nil, Err("invalid_request")
	}
	m.mu.RLock()
	record, ok := m.records[nodeID]
	m.mu.RUnlock()
	if !ok || record.Revoked {
		return nil, Err("not_found")
	}
	peer, ok := m.hub.Peer(nodeID)
	if !ok || peer == nil || !peer.Connected() {
		return nil, Err("node_offline")
	}
	return peer, nil
}

func (m *NodeManager) call(ctx context.Context, nodeID, method string, params, result any) *ApiError {
	peer, apiErr := m.peer(nodeID)
	if apiErr != nil {
		return apiErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := peer.Call(ctx, method, params, result); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return Err("cancelled")
		}
		return nodeEventError(err)
	}
	return nil
}

func (s *Service) StopNodeService(ctx context.Context, nodeID, serviceID string) (EngineState, *ApiError) {
	if s.nodes == nil || strings.TrimSpace(serviceID) == "" {
		return EngineState{}, Err("invalid_request")
	}
	if apiErr := s.nodeSweepGuard(ctx, nodeID); apiErr != nil {
		return EngineState{}, apiErr
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodServiceStop, map[string]any{"service_id": serviceID}, &raw); err != nil {
		return EngineState{}, err
	}
	service := EngineState{ServiceID: serviceID, State: "stopping"}
	if len(raw) > 0 {
		var err error
		if service, err = decodeRemoteService(raw); err != nil {
			return EngineState{}, Err("remote_rpc_failed")
		}
	}
	service.ServiceID, service.State = cmp.Or(service.ServiceID, serviceID), cmp.Or(service.State, "stopping")
	s.nodes.publishServiceUpdate(nodeID, service, "", "")
	return service, nil
}

func (s *Service) GetNodeServiceLogs(ctx context.Context, nodeID, serviceID string, maxLines int) (string, *ApiError) {
	if s.nodes == nil || strings.TrimSpace(serviceID) == "" {
		return "", Err("invalid_request")
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodServiceLogs, map[string]any{"service_id": serviceID, "max_lines": maxLines}, &raw); err != nil {
		return "", err
	}
	var resp struct {
		Logs string `json:"logs"`
		Log  string `json:"log"`
		Text string `json:"text"`
	}
	if decodeNodePayload(raw, nil, &resp) == nil {
		return cmp.Or(resp.Logs, resp.Log, resp.Text), nil
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return "", Err("remote_rpc_failed")
	}
	return text, nil
}

func decodeRemoteRawList(raw json.RawMessage, keys ...string) ([]json.RawMessage, error) {
	var records []json.RawMessage
	if json.Unmarshal(raw, &records) == nil {
		return records, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	for _, key := range keys {
		if payload, ok := env[key]; ok {
			if json.Unmarshal(payload, &records) == nil && records != nil {
				return records, nil
			}
		}
	}
	return nil, errors.New("invalid remote list")
}

func decodeRemoteList[T any](raw json.RawMessage, keys []string, decode func(json.RawMessage) (T, error)) ([]T, error) {
	records, err := decodeRemoteRawList(raw, keys...)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(records))
	for _, rec := range records {
		item, err := decode(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func decodeRemoteTasks(raw json.RawMessage) ([]RunTask, error) {
	tasks, err := decodeRemoteList(raw, []string{"jobs", "tasks"}, decodeRemoteTask)
	if err != nil {
		task, singleErr := decodeRemoteTask(raw)
		if singleErr != nil {
			return nil, singleErr
		}
		return []RunTask{task}, nil
	}
	return tasks, nil
}

func actionParams(action string, req any) map[string]any {
	raw, _ := json.Marshal(req)
	params := map[string]any{}
	_ = json.Unmarshal(raw, &params)
	params["action"] = action
	return params
}

func (s *Service) startNodeBenchmark(ctx context.Context, nodeID, action string, req any) ([]RunTask, *ApiError) {
	if apiErr := s.nodeSweepGuard(ctx, nodeID); apiErr != nil {
		return nil, apiErr
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodJobStart, actionParams(action, req), &raw); err != nil {
		return nil, err
	}
	tasks, err := decodeRemoteTasks(raw)
	if err != nil {
		return nil, Err("remote_rpc_failed")
	}
	jobs := make([]RemoteNodeJob, len(tasks))
	for i, task := range tasks {
		jobs[i] = RemoteNodeJob{Task: task}
	}
	s.nodes.publishJobUpdates(nodeID, jobs...)
	return tasks, nil
}

func (s *Service) startNodeBenchmarkConfigs(ctx context.Context, nodeID, action string, req NodeBenchmarkStartRequest) ([]RunTask, *ApiError) {
	if s.nodes == nil || len(req.ConfigPaths) == 0 {
		return nil, Err("invalid_request")
	}
	for _, path := range req.ConfigPaths {
		if !validOpaqueRemotePath(path) {
			return nil, Err("invalid_request")
		}
	}
	return s.startNodeBenchmark(ctx, nodeID, action, req)
}

func (s *Service) StartNodeBenchmark(ctx context.Context, nodeID string, req NodeBenchmarkStartRequest) ([]RunTask, *ApiError) {
	return s.startNodeBenchmarkConfigs(ctx, nodeID, "start", req)
}

func (s *Service) RerunNodeBenchmark(ctx context.Context, nodeID string, req NodeBenchmarkStartRequest) ([]RunTask, *ApiError) {
	return s.startNodeBenchmarkConfigs(ctx, nodeID, "rerun", req)
}

func (s *Service) ResumeNodeBenchmark(ctx context.Context, nodeID string, req ResumeRunRequest) ([]RunTask, *ApiError) {
	if s.nodes == nil || !validOpaqueRemotePath(req.FromRun) {
		return nil, Err("invalid_request")
	}
	return s.startNodeBenchmark(ctx, nodeID, "resume", req)
}

func (s *Service) CancelNodeBenchmark(ctx context.Context, nodeID, jobID string) (RunTask, *ApiError) {
	if s.nodes == nil || strings.TrimSpace(jobID) == "" {
		return RunTask{}, Err("invalid_request")
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodJobCancel, map[string]any{"job_id": jobID}, &raw); err != nil {
		return RunTask{}, err
	}
	tasks, err := decodeRemoteTasks(raw)
	if err != nil || len(tasks) != 1 {
		return RunTask{}, Err("remote_rpc_failed")
	}
	s.nodes.publishJobUpdates(nodeID, RemoteNodeJob{Task: tasks[0]})
	return tasks[0], nil
}

func (s *Service) RefreshNodeDevice(ctx context.Context, nodeID string) (DeviceResponse, *ApiError) {
	if s.nodes == nil {
		return DeviceResponse{}, Err("not_found")
	}
	return s.nodes.refreshNodeDevice(ctx, nodeID, true)
}

func (m *NodeManager) refreshNodeDevice(ctx context.Context, nodeID string, manual bool) (DeviceResponse, *ApiError) {
	rt := m.runtime(nodeID)
	if rt == nil {
		return DeviceResponse{}, Err("not_found")
	}
	rt.mu.Lock()
	if manual {
		if rt.Refreshing {
			rt.mu.Unlock()
			return DeviceResponse{}, Conflict("refresh_in_progress")
		}
		rt.Refreshing = true
	}
	rt.deviceRefreshSeq++
	refreshSeq := rt.deviceRefreshSeq
	rt.mu.Unlock()

	startedAt := time.Now().UTC()
	var raw, snapshot json.RawMessage
	failure := m.call(ctx, nodeID, remote.MethodNodeDeviceCheck, struct{}{}, &raw)
	if failure == nil {
		if decodeNodePayload(raw, []string{"snapshot", "device"}, &snapshot) != nil || !isDeviceSnapshot(snapshot) {
			failure = Err("remote_rpc_failed")
		} else {
			failure = m.cacheNodeDevice(nodeID, snapshot, startedAt, refreshSeq)
		}
	}
	rt.mu.Lock()
	if manual {
		rt.Refreshing = false
	}
	if refreshSeq >= rt.appliedDeviceSeq && !newerNodeSnapshot(rt.DeviceSnapshot.CapturedAt, startedAt) {
		rt.DeviceSnapshot.LastError = failure
	}
	response := clone(rt.DeviceSnapshot)
	rt.mu.Unlock()
	if failure != nil {
		return DeviceResponse{}, failure
	}
	m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "device": response.Snapshot})
	return response, nil
}

func (s *Service) RefreshNodeAssets(ctx context.Context, nodeID string) (AssetsState, *ApiError) {
	if s.nodes == nil {
		return AssetsState{}, Err("not_found")
	}
	return s.nodes.refreshNodeAssets(ctx, nodeID, true)
}

func (m *NodeManager) refreshNodeAssets(ctx context.Context, nodeID string, manual bool) (AssetsState, *ApiError) {
	return m.refreshNodeAssetsAt(ctx, nodeID, manual, time.Now().UTC())
}

func (m *NodeManager) refreshNodeAssetsAt(ctx context.Context, nodeID string, manual bool, startedAt time.Time) (AssetsState, *ApiError) {
	rt := m.runtime(nodeID)
	if rt == nil {
		return AssetsState{}, Err("not_found")
	}
	rt.mu.Lock()
	if manual {
		if rt.AssetsSnapshot.AssetsRefreshing {
			rt.mu.Unlock()
			return AssetsState{}, Conflict("refresh_in_progress")
		}
		rt.AssetsSnapshot.AssetsRefreshing = true
	}
	rt.assetsScanSeq++
	scanSeq := rt.assetsScanSeq
	rt.mu.Unlock()

	var raw, snapshot json.RawMessage
	var parsed inferyard.AssetScan
	failure := m.call(ctx, nodeID, remote.MethodNodeAssetsScan, map[string]any{"include_engine_meta": true}, &raw)
	if failure == nil {
		err := decodeNodePayload(raw, []string{"snapshot", "assets"}, &snapshot)
		if err == nil {
			parsed, err = inferyard.ParseAssetScan(snapshot)
		}
		if err != nil {
			failure = Err("remote_rpc_failed")
		}
	}

	m.mu.Lock()
	rt.mu.Lock()
	if manual {
		rt.AssetsSnapshot.AssetsRefreshing = false
	}
	if scanSeq >= rt.appliedAssetsSeq && !newerNodeSnapshot(rt.AssetsSnapshot.CapturedAt, startedAt) {
		if failure == nil {
			if m.runtimes[nodeID] != rt {
				failure = Err("not_found")
			} else {
				captured := startedAt.Format(time.RFC3339Nano)
				prev := m.records[nodeID]
				rec := prev
				rec.CachedAssetsSnapshot, rec.CachedAssetsCapturedAt = snapshot, &captured
				m.records[nodeID] = rec
				if m.persistLocked() != nil {
					m.records[nodeID] = prev
					failure = Err("internal_error")
				} else {
					rt.AssetsSnapshot.Snapshot, rt.AssetsSnapshot.CapturedAt, rt.AssetsSnapshot.Parsed = snapshot, &captured, &parsed
					rt.appliedAssetsSeq = scanSeq
					m.commitCompletedDownloadsLocked(nodeID, rt)
				}
			}
		}
		rt.AssetsSnapshot.AssetsError = failure
	}
	response := clone(rt.AssetsSnapshot)
	rt.mu.Unlock()
	m.mu.Unlock()
	if failure != nil {
		return AssetsState{}, failure
	}
	m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "assets": response.Snapshot})
	return response, nil
}

func isDeviceSnapshot(raw json.RawMessage) bool {
	return bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) && json.Valid(raw)
}

func newerNodeSnapshot(capturedAt *string, startedAt time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, str(capturedAt))
	return err == nil && t.After(startedAt)
}

func catalogForPlatform(platform string) []EngineFamilyCatalog {
	families := DefaultEngineCatalog().Families()
	out := make([]EngineFamilyCatalog, 0, len(families))
	for _, family := range families {
		family.Releases = family.ReleasesForPlatform(platform, false)
		if len(family.Releases) > 0 {
			out = append(out, family)
		}
	}
	return out
}

func (s *Service) EngineCatalogForNode(nodeID string) ([]EngineFamilyCatalog, *ApiError) {
	if isLocalNode(nodeID) {
		return catalogForPlatform(goruntime.GOOS + "/" + goruntime.GOARCH), nil
	}
	if s.nodes == nil || !validNodeID(nodeID) {
		return nil, Err("not_found")
	}
	s.nodes.mu.RLock()
	record, ok := s.nodes.records[nodeID]
	s.nodes.mu.RUnlock()
	if !ok || record.Revoked {
		return nil, Err("not_found")
	}
	platform := nodeRecordPlatform(record)
	if platform == "" {
		return nil, Err("node_platform_unknown")
	}
	return catalogForPlatform(platform), nil
}

func nodeRecordPlatform(record NodeRecord) string {
	if platform := strings.TrimSpace(record.Platform); platform != "" {
		return platform
	}
	if record.OS != "" && record.Arch != "" {
		return record.OS + "/" + record.Arch
	}
	return ""
}

func remoteEngineBuild(req ManagedEngineInstallRequest) (EngineFamilyCatalog, EngineRelease, EnginePlatformBuild, *ApiError) {
	platform := strings.TrimSpace(req.TargetPlatform)
	family, ok := DefaultEngineCatalog().FamilyByID(strings.TrimSpace(req.Family))
	if !ok {
		return EngineFamilyCatalog{}, EngineRelease{}, EnginePlatformBuild{}, Err("invalid_request")
	}
	for _, release := range family.ReleasesForPlatform(platform, false) {
		if release.ID != strings.TrimSpace(req.ReleaseID) {
			continue
		}
		for _, build := range release.Builds {
			if build.ID == strings.TrimSpace(req.BuildID) && (build.CanManagedVenvInstallOn(platform) || build.CanDirectDownloadOn(platform)) {
				return family, release, build, nil
			}
		}
	}
	return EngineFamilyCatalog{}, EngineRelease{}, EnginePlatformBuild{}, Err("invalid_request")
}

func (m *NodeManager) fillNodeEngineDownload(nodeID string, req *NodeDownloadStartRequest) *ApiError {
	m.mu.RLock()
	record, ok := m.records[nodeID]
	m.mu.RUnlock()
	if !ok || record.Revoked {
		return Err("not_found")
	}
	platform := nodeRecordPlatform(record)
	targetPlatform := cmp.Or(strings.TrimSpace(req.TargetPlatform), platform)
	if targetPlatform == "" || (platform != "" && targetPlatform != platform) {
		return Err("invalid_request")
	}
	_, release, build, failure := remoteEngineBuild(ManagedEngineInstallRequest{
		Family: req.Family, ReleaseID: req.ReleaseID, BuildID: req.BuildID, TargetPlatform: targetPlatform,
	})
	if failure != nil {
		return failure
	}
	req.Family, req.ReleaseID, req.BuildID, req.TargetPlatform = strings.TrimSpace(req.Family), release.ID, build.ID, targetPlatform
	req.InstallMode, req.SourceURL = string(build.AcquireMode), managedEngineSourceURL(release, build)
	if build.Profile != "" {
		req.RuntimeProfile = build.Profile
	}
	if strings.TrimSpace(req.OutName) == "" && req.Family == "llama-cpp" &&
		(strings.Contains(strings.ToLower(build.Variant), "cuda") || strings.Contains(strings.ToLower(build.Profile), "cuda")) {
		req.OutName = sanitizeNodeReleaseID(req.Family + "-" + release.ID + "-cuda")
	}
	var runtimeArchives []NodeRuntimeArchive
	for _, artifact := range build.Artifacts {
		if artifact.Role == "runtime" && artifact.URL != "" {
			runtimeArchives = append(runtimeArchives, NodeRuntimeArchive{SourceURL: artifact.URL, ExpectedSHA256: artifact.SHA256, Bytes: artifact.Bytes})
		} else if artifact.Role != "runtime" && artifact.SHA256 != "" {
			req.ExpectedSHA256 = artifact.SHA256
		}
	}
	if len(runtimeArchives) == 1 {
		req.RuntimeSourceURL, req.RuntimeExpectedSHA256 = runtimeArchives[0].SourceURL, runtimeArchives[0].ExpectedSHA256
	} else if len(runtimeArchives) > 1 {
		req.RuntimeSources = runtimeArchives
	}
	if build.ManagedSpec != nil {
		req.Python, req.Packages, req.WheelURLs = build.ManagedSpec.Python, build.ManagedSpec.Packages, build.ManagedSpec.WheelURLs
	}
	return nil
}

func (s *Service) CleanNodeWorkspace(ctx context.Context, nodeID string) (WorkspaceCleanupResult, *ApiError) {
	if s.nodes == nil {
		return WorkspaceCleanupResult{}, Err("not_found")
	}
	var result WorkspaceCleanupResult
	if err := s.nodes.call(ctx, nodeID, remote.MethodWorkspaceClean, map[string]any{}, &result); err != nil {
		return WorkspaceCleanupResult{}, err
	}
	return result, nil
}
