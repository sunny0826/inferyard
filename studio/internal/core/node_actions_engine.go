package core

import (
	"bytes"
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	goruntime "runtime"
	"strings"
	"time"
)

func (s *Service) RefreshNodeDevice(ctx context.Context, nodeID string) (DeviceResponse, *ApiError) {
	if s.nodes == nil {
		return DeviceResponse{}, Err("not_found")
	}
	return s.nodes.refreshNodeDevice(ctx, nodeID, true)
}

func (m *NodeManager) refreshNodeDevice(ctx context.Context, nodeID string, manual bool) (DeviceResponse, *ApiError) {
	runtime := m.runtime(nodeID)
	if runtime == nil {
		return DeviceResponse{}, Err("not_found")
	}
	if manual {
		runtime.mu.Lock()
		if runtime.Refreshing {
			runtime.mu.Unlock()
			return DeviceResponse{}, Conflict("refresh_in_progress")
		}
		runtime.Refreshing = true
		runtime.mu.Unlock()
	}

	startedAt := time.Now().UTC()
	var raw, snapshot json.RawMessage
	failure := m.call(ctx, nodeID, remote.MethodNodeDeviceCheck, struct{}{}, &raw)
	if failure == nil {
		if decodeNodePayload(raw, []string{"snapshot", "device"}, &snapshot) != nil || !isDeviceSnapshot(snapshot) {
			failure = Err("remote_rpc_failed")
		} else {
			failure = m.cacheNodeDevice(nodeID, snapshot, startedAt)
		}
	}
	runtime.mu.Lock()
	if manual {
		runtime.Refreshing = false
	}
	if !newerNodeSnapshot(runtime.DeviceSnapshot.CapturedAt, startedAt) {
		runtime.DeviceSnapshot.LastError = failure
	}
	response := clone(runtime.DeviceSnapshot)
	runtime.mu.Unlock()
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
	runtime := m.runtime(nodeID)
	if runtime == nil {
		return AssetsState{}, Err("not_found")
	}
	if manual {
		runtime.mu.Lock()
		if runtime.AssetsSnapshot.AssetsRefreshing {
			runtime.mu.Unlock()
			return AssetsState{}, Conflict("refresh_in_progress")
		}
		runtime.AssetsSnapshot.AssetsRefreshing = true
		runtime.mu.Unlock()
	}

	startedAt := time.Now().UTC()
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
	runtime.mu.Lock()
	if manual {
		runtime.AssetsSnapshot.AssetsRefreshing = false
	}
	if !newerNodeSnapshot(runtime.AssetsSnapshot.CapturedAt, startedAt) {
		if failure == nil {
			if m.runtimes[nodeID] != runtime {
				failure = Err("not_found")
			} else {
				captured := startedAt.Format(time.RFC3339Nano)
				record := m.records[nodeID]
				record.CachedAssetsSnapshot, record.CachedAssetsCapturedAt = snapshot, &captured
				m.records[nodeID] = record
				runtime.AssetsSnapshot.Snapshot = snapshot
				runtime.AssetsSnapshot.CapturedAt = &captured
				runtime.AssetsSnapshot.Parsed = &parsed
				if m.persistLocked() != nil {
					failure = Err("internal_error")
				}
			}
		}
		runtime.AssetsSnapshot.AssetsError = failure
	}
	response := cloneAssetsState(runtime.AssetsSnapshot)
	runtime.mu.Unlock()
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
	if nodeID == "" || nodeID == LocalNodeID {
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
	platform := strings.TrimSpace(record.Platform)
	if platform == "" && record.OS != "" && record.Arch != "" {
		return record.OS + "/" + record.Arch
	}
	return platform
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
			if build.ID == strings.TrimSpace(req.BuildID) &&
				(build.CanManagedVenvInstallOn(platform) || build.CanDirectDownloadOn(platform)) {
				return family, release, build, nil
			}
		}
	}
	return EngineFamilyCatalog{}, EngineRelease{}, EnginePlatformBuild{}, Err("invalid_request")
}

func (m *NodeManager) nodeEngineBuild(nodeID string, req ManagedEngineInstallRequest) (EngineRelease, EnginePlatformBuild, string, *ApiError) {
	m.mu.RLock()
	record, ok := m.records[nodeID]
	m.mu.RUnlock()
	if !ok || record.Revoked {
		return EngineRelease{}, EnginePlatformBuild{}, "", Err("not_found")
	}
	platform := nodeRecordPlatform(record)
	req.TargetPlatform = strings.TrimSpace(req.TargetPlatform)
	if req.TargetPlatform == "" {
		req.TargetPlatform = platform
	}
	if req.TargetPlatform == "" || platform != "" && req.TargetPlatform != platform {
		return EngineRelease{}, EnginePlatformBuild{}, "", Err("invalid_request")
	}
	_, release, build, failure := remoteEngineBuild(req)
	return release, build, req.TargetPlatform, failure
}

func (m *NodeManager) fillNodeEngineDownload(nodeID string, req *NodeDownloadStartRequest) *ApiError {
	selection := ManagedEngineInstallRequest{
		Family: req.Family, ReleaseID: req.ReleaseID, BuildID: req.BuildID, TargetPlatform: req.TargetPlatform,
	}
	release, build, platform, failure := m.nodeEngineBuild(nodeID, selection)
	if failure != nil {
		return failure
	}
	req.Family, req.ReleaseID, req.BuildID = strings.TrimSpace(req.Family), release.ID, build.ID
	req.TargetPlatform = platform
	applyNodeEngineBuild(req, release, build)
	return nil
}

func applyNodeEngineBuild(req *NodeDownloadStartRequest, release EngineRelease, build EnginePlatformBuild) {
	req.InstallMode = string(build.AcquireMode)
	req.SourceURL = managedEngineSourceURL(release, build)
	if build.Profile != "" {
		req.RuntimeProfile = build.Profile
	}
	if strings.TrimSpace(req.OutName) == "" && strings.TrimSpace(req.Family) == "llama-cpp" &&
		(strings.Contains(strings.ToLower(build.Variant), "cuda") || strings.Contains(strings.ToLower(build.Profile), "cuda")) {
		req.OutName = sanitizeNodeReleaseID(req.Family + "-" + release.ID + "-cuda")
	}
	for _, artifact := range build.Artifacts {
		if artifact.Role == "runtime" && artifact.URL != "" {
			req.RuntimeSourceURL = artifact.URL
			if artifact.SHA256 != "" {
				req.RuntimeExpectedSHA256 = artifact.SHA256
			}
		} else if artifact.Role != "runtime" && artifact.SHA256 != "" {
			req.ExpectedSHA256 = artifact.SHA256
		}
	}
	if build.ManagedSpec != nil {
		req.Python = build.ManagedSpec.Python
		req.Packages = build.ManagedSpec.Packages
		req.WheelURLs = build.ManagedSpec.WheelURLs
	}
}

func (s *Service) InstallNodeManagedEngine(ctx context.Context, nodeID string, req ManagedEngineInstallRequest) (NodeOperation, *ApiError) {
	if s.nodes == nil || !validNodeID(nodeID) {
		return NodeOperation{}, Err("invalid_request")
	}
	release, build, platform, failure := s.nodes.nodeEngineBuild(nodeID, req)
	if failure != nil {
		return NodeOperation{}, failure
	}
	spec := NodeDownloadStartRequest{Family: strings.TrimSpace(req.Family)}
	applyNodeEngineBuild(&spec, release, build)
	params := map[string]any{
		"family": req.Family, "release_id": req.ReleaseID, "build_id": req.BuildID,
		"target_platform": platform, "install_mode": spec.InstallMode,
		"source_url": spec.SourceURL, "release_version": release.Version,
	}
	if spec.OutName != "" {
		params["out_name"] = spec.OutName
	}
	if spec.RuntimeProfile != "" {
		params["runtime_profile"] = spec.RuntimeProfile
	}
	if spec.ExpectedSHA256 != "" {
		params["expected_sha256"] = spec.ExpectedSHA256
	}
	if spec.RuntimeSourceURL != "" {
		params["runtime_source_url"] = spec.RuntimeSourceURL
	}
	if spec.RuntimeExpectedSHA256 != "" {
		params["runtime_expected_sha256"] = spec.RuntimeExpectedSHA256
	}
	if build.ManagedSpec != nil {
		params["python"], params["packages"], params["wheel_urls"] = spec.Python, spec.Packages, spec.WheelURLs
	}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodNodeEngineInstall, params, &raw); err != nil {
		return NodeOperation{}, err
	}
	operation := NodeOperation{State: "submitted", Detail: raw}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &operation)
		if operation.State == "" {
			operation.State = "submitted"
		}
		if len(operation.Detail) == 0 {
			operation.Detail = raw
		}
	}
	return operation, nil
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
