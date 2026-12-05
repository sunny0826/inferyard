package core

import (
	"context"
	"inferyard/studio/internal/l10n"
	"strings"
	"sync"
	"time"
)

func collectNodeUpstreamTargets(entries []registryEntry, versionByName map[string]string, platform string) []engineCheckUpstreamTarget {
	seen := map[string]engineCheckUpstreamTarget{}
	for _, entry := range entries {
		fam := normalizeCatalogFamilyID(entry.engine.Family, entry.family, entry.engine.Name, entry.path)
		switch fam {
		case "llama-cpp":
			instHint := strings.TrimSpace(versionByName[entry.engine.Name])
			if instHint == "" {
				instHint = strings.TrimSpace(entry.engine.Version)
			}
			dist := remoteLlamaDistribution(entry, instHint)
			key := "llama-cpp:" + dist
			seen[key] = engineCheckUpstreamTarget{key: key, family: fam, distribution: dist, platform: platform}
		case "polystrata":
			seen["polystrata"] = engineCheckUpstreamTarget{key: "polystrata", family: fam, distribution: "simplexai-labs", platform: platform}
		case "strata":
			seen["strata"] = engineCheckUpstreamTarget{key: "strata", family: fam, distribution: "Niko1221", platform: platform}
		case "mlx-lm":
			seen["mlx-lm"] = engineCheckUpstreamTarget{key: "mlx-lm", family: fam, distribution: "PyPI", platform: platform}
		case "vllm":
			pyMinor := parsePythonMinor(entry.engine.Python)
			if pyMinor == "" {
				pyMinor = "12"
			}
			key := vllmCacheKey(platform, pyMinor)
			seen[key] = engineCheckUpstreamTarget{key: key, family: fam, distribution: "PyPI", platform: platform, pyMinor: pyMinor}
		}
	}
	targets := make([]engineCheckUpstreamTarget, 0, len(seen))
	for _, t := range seen {
		targets = append(targets, t)
	}
	return targets
}

// NodeEngineUpdates computes cached update availability for engines on local or a remote node.
func (s *Service) NodeEngineUpdates(nodeID string) EngineUpdatesStatus {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.EngineUpdateStatus()
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return EngineUpdatesStatus{State: EngineUpdateCheckIdle, Updates: map[string]EngineUpdateInfo{}}
	}
	_, entries, versionByName := projectNodeRegistry(snap)
	var remote map[string]remoteEngineRelease
	if s.engineUpdater != nil {
		s.engineUpdater.loadCacheOnce()
		remote = s.engineUpdater.remoteSnapshot()
	}
	state := snap.EngineUpdateState
	if state == "" {
		state = EngineUpdateCheckIdle
	}
	platform := nodeRecordPlatform(snap.Record)
	if platform == "" {
		platform = CurrentPlatform()
	}
	updates := evaluateEngineUpdates(entries, versionByName, EngineCheckOverview{}, remote, platform, true, "12")
	return EngineUpdatesStatus{
		State:          state,
		CheckedAt:      clone(snap.EngineUpdateCheckedAt),
		UpdatableCount: countUpdatableEngineTargets(updates),
		Error:          clone(snap.EngineUpdateErr),
		Updates:        updates,
	}
}

// CheckNodeEngineUpdates refreshes upstream releases for a node's installed engines and evaluates updates.
func (s *Service) CheckNodeEngineUpdates(ctx context.Context, nodeID string) (EngineUpdatesStatus, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.CheckEngineUpdates(ctx)
	}
	if ctx == nil {
		ctx = s.ctx
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return EngineUpdatesStatus{}, apiErr
	}
	platform := nodeRecordPlatform(snap.Record)
	if platform == "" {
		platform = CurrentPlatform()
	}
	_, entries, versionByName := projectNodeRegistry(snap)
	targets := collectNodeUpstreamTargets(entries, versionByName, platform)
	var fetchErr *ApiError
	nowTime := time.Now().UTC()
	if s.engineUpdater != nil {
		nowTime = s.engineUpdater.opts.Now().UTC()
	}
	if len(targets) > 0 && s.engineUpdater != nil {
		m := s.engineUpdater
		m.loadCacheOnce()
		client, err := m.httpClient()
		if err != nil {
			fetchErr = err
		} else {
			type res struct {
				target  engineCheckUpstreamTarget
				release remoteEngineRelease
				err     error
			}
			results := make([]res, len(targets))
			var wg sync.WaitGroup
			for i, target := range targets {
				wg.Add(1)
				go func(idx int, t engineCheckUpstreamTarget) {
					defer wg.Done()
					rel, rErr := m.fetchUpstreamRelease(ctx, client, t)
					results[idx] = res{target: t, release: rel, err: rErr}
				}(i, target)
			}
			wg.Wait()
			succeeded := 0
			var firstErr error
			m.mu.Lock()
			for _, r := range results {
				if r.err != nil {
					if firstErr == nil {
						firstErr = r.err
					}
					continue
				}
				if strings.TrimSpace(r.release.Version) != "" {
					r.release.FetchedAt = nowTime
					prev, hasPrev := m.remote[r.target.key]
					m.remote[r.target.key] = mergeRemoteEngineRelease(prev, hasPrev, r.release)
					succeeded++
				}
			}
			if succeeded > 0 {
				m.saveCacheLocked()
			}
			m.mu.Unlock()
			if succeeded == 0 && firstErr != nil {
				fetchErr = &ApiError{
					Code:    "engine_update_check_failed",
					Message: l10n.TR("core.engine_update.err.check_failed"),
				}
			}
		}
	}
	if rt := s.nodes.runtime(nodeID); rt != nil {
		rt.mu.Lock()
		if fetchErr != nil {
			rt.EngineUpdateState = EngineUpdateCheckError
			rt.EngineUpdateErr = clone(fetchErr)
		} else {
			nowStr := nowTime.Format(time.RFC3339)
			rt.EngineUpdateState = EngineUpdateCheckReady
			rt.EngineUpdateCheckedAt = &nowStr
			rt.EngineUpdateErr = nil
		}
		rt.mu.Unlock()
	}
	status := s.NodeEngineUpdates(nodeID)
	s.Bus.Publish("node.engine_updates", map[string]any{"node_id": nodeID, "status": status})
	if fetchErr != nil {
		return status, fetchErr
	}
	return status, nil
}

func sanitizeNodeReleaseID(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "latest"
	}
	return out
}

func matchCatalogBuildForUpdate(familyID, releaseID, platform, downloadURL string, wantCUDA bool) (string, string) {
	family, ok := DefaultEngineCatalog().FamilyByID(familyID)
	if !ok {
		return "", ""
	}
	for _, rel := range family.ReleasesForPlatform(platform, false) {
		for _, build := range rel.Builds {
			if downloadURL != "" {
				for _, art := range build.Artifacts {
					if art.URL == downloadURL {
						return rel.ID, build.ID
					}
				}
			}
		}
	}
	if releaseID == "" {
		return "", ""
	}
	for _, rel := range family.ReleasesForPlatform(platform, false) {
		if rel.ID != releaseID {
			continue
		}
		for _, build := range rel.Builds {
			isCUDA := strings.Contains(strings.ToLower(build.Variant), "cuda") || strings.Contains(strings.ToLower(build.Profile), "cuda")
			if wantCUDA == isCUDA && (build.CanDirectDownloadOn(platform) || build.CanManagedVenvInstallOn(platform)) {
				return rel.ID, build.ID
			}
		}
	}
	return "", ""
}

// BuildNodeEngineUpdateRequest builds a one-click engine upgrade download request for a remote node.
func (s *Service) BuildNodeEngineUpdateRequest(nodeID, engineName string) (NodeDownloadStartRequest, *ApiError) {
	if !validNodeID(nodeID) || strings.TrimSpace(engineName) == "" {
		return NodeDownloadStartRequest{}, Err("invalid_request")
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return NodeDownloadStartRequest{}, apiErr
	}
	reg, _, _ := projectNodeRegistry(snap)
	var target *EngineAsset
	for i := range reg.Engines {
		if reg.Engines[i].Name == engineName {
			target = &reg.Engines[i]
			break
		}
	}
	if target == nil {
		return NodeDownloadStartRequest{}, Err("not_found")
	}
	updates := s.NodeEngineUpdates(nodeID)
	info, ok := updates.Updates[engineName]
	if !ok || !info.CanOneClickUpdate() {
		return NodeDownloadStartRequest{}, Conflict("engine_update_not_available")
	}
	platform := nodeRecordPlatform(snap.Record)
	title := strings.TrimSpace(info.Family + " " + info.LatestVersion)
	req := NodeDownloadStartRequest{
		Kind:           "engine",
		Title:          title,
		Family:         info.Family,
		ReleaseID:      info.ReleaseID,
		TargetPlatform: platform,
		Upgrade:        true,
	}
	if target.Deletable {
		req.ReplacePath = target.Path
	}
	switch info.Action {
	case EngineUpdateActionVenv:
		if !target.Deletable {
			return NodeDownloadStartRequest{}, Conflict("engine_update_not_available")
		}
		req.InstallMode = "managed_venv"
		req.ReleaseID = sanitizeNodeReleaseID(info.LatestVersion)
		if platform == "darwin/arm64" && len(info.WheelURLs) > 0 {
			req.WheelURLs = append([]string(nil), info.WheelURLs...)
		} else {
			req.Packages = []string{info.Family}
		}
	case EngineUpdateActionDownload:
		req.InstallMode = "binary"
		req.Source = "github"
		req.SourceURL = info.DownloadURL
		req.TotalBytes = info.AssetBytes
		wantCUDA := strings.Contains(strings.ToLower(target.Distribution), "cuda")
		if relID, buildID := matchCatalogBuildForUpdate(info.Family, info.ReleaseID, platform, info.DownloadURL, wantCUDA); buildID != "" {
			req.ReleaseID = relID
			req.BuildID = buildID
		} else if req.ReleaseID == "" {
			req.ReleaseID = sanitizeNodeReleaseID(info.LatestVersion)
		}
		if info.Family == "llama-cpp" {
			if wantCUDA {
				req.OutName = sanitizeNodeReleaseID(req.Family + "-" + req.ReleaseID + "-cuda")
			} else if platform == "windows/amd64" || platform == "linux/amd64" {
				req.OutName = sanitizeNodeReleaseID(req.Family + "-" + req.ReleaseID + "-cpu")
			}
		}
	default:
		return NodeDownloadStartRequest{}, Conflict("engine_update_not_available")
	}
	return req, nil
}

// UpdateNodeEngine starts a one-click engine upgrade download on a remote node.
func (s *Service) UpdateNodeEngine(ctx context.Context, nodeID, engineName string) (RemoteDownloadTask, *ApiError) {
	req, apiErr := s.BuildNodeEngineUpdateRequest(nodeID, engineName)
	if apiErr != nil {
		return RemoteDownloadTask{}, apiErr
	}
	return s.StartNodeDownload(ctx, nodeID, req)
}
