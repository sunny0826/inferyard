package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const nodeProbeTimeout = 5 * time.Second

func (s *Service) RenameNode(nodeID, displayName string) (NodeRecord, *ApiError) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || utf8.RuneCountInString(displayName) > 80 {
		return NodeRecord{}, Err("invalid_request")
	}
	m := s.nodes
	if m == nil {
		return NodeRecord{}, Err("not_found")
	}
	var record NodeRecord
	var failure *ApiError
	if nodeID == LocalNodeID {
		m.mu.Lock()
		previous := m.localDisplayName
		m.localDisplayName = displayName
		if m.persistLocked() != nil {
			m.localDisplayName = previous
			failure = Err("internal_error")
		}
		m.mu.Unlock()
		record = s.localNodeRecord()
		record.DisplayName = displayName
	} else {
		record, failure = m.renameRemoteNode(nodeID, displayName)
	}
	if failure != nil {
		return NodeRecord{}, failure
	}
	s.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "record": record})
	if nodeID != LocalNodeID {
		s.Bus.Publish("node.tunnel.updated", map[string]any{"node_id": nodeID})
	}
	return record, nil
}

func (m *NodeManager) renameRemoteNode(nodeID, displayName string) (NodeRecord, *ApiError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous, ok := m.records[nodeID]
	if !ok || previous.Revoked {
		return NodeRecord{}, Err("not_found")
	}
	record := previous
	record.DisplayName = displayName
	m.records[nodeID] = record
	if m.persistLocked() != nil {
		m.records[nodeID] = previous
		return NodeRecord{}, Err("internal_error")
	}
	return record, nil
}

func (s *Service) ProbeNode(ctx context.Context, nodeID string) (NodeProbeResult, *ApiError) {
	if nodeID == LocalNodeID {
		_ = s.RefreshDevice()
		return NodeProbeResult{NodeID: nodeID, Online: true, CheckedAt: time.Now().UTC()}, nil
	}
	m := s.nodes
	if m == nil || !validNodeID(nodeID) || m.runtime(nodeID) == nil {
		return NodeProbeResult{}, Err("not_found")
	}
	if ctx == nil {
		ctx = s.ctx
	}
	pingCtx, cancel := context.WithTimeout(ctx, nodeProbeTimeout)
	defer cancel()

	var ping struct {
		OK                 *bool  `json:"ok"`
		CLIVersion         string `json:"cli_version"`
		AutostartInstalled *bool  `json:"autostart_installed"`
	}
	start := time.Now()
	pingErr := m.call(pingCtx, nodeID, remote.MethodNodePing, struct{}{}, &ping)
	latencyMS := max(1, int(time.Since(start).Milliseconds()))
	checkedAt := time.Now().UTC()
	if pingErr != nil && pingErr.Code == "method_not_found" {
		if _, peerErr := m.peer(nodeID); peerErr == nil {
			// Legacy pre-node.ping agent answered on the active mTLS control stream.
			pingErr = nil
		}
	}
	if pingErr == nil && ping.OK != nil && !*ping.OK {
		pingErr = Err("remote_rpc_failed")
	}
	result := NodeProbeResult{NodeID: nodeID, Online: pingErr == nil, CheckedAt: checkedAt, Error: pingErr}

	m.mu.Lock()
	record := m.records[nodeID]
	runtime := m.runtimes[nodeID]
	if runtime == nil || record.Revoked {
		m.mu.Unlock()
		return NodeProbeResult{}, Err("not_found")
	}
	if result.Online {
		result.LatencyMS = &latencyMS
		record.LastSeenAt = &checkedAt
		if ping.CLIVersion != "" {
			record.CLIVersion = ping.CLIVersion
		}
		if ping.AutostartInstalled != nil {
			record.AutostartInstalled = ping.AutostartInstalled
		}
		m.records[nodeID] = record
	}
	result.LastSeenAt = record.LastSeenAt
	runtime.mu.Lock()
	runtime.Online, runtime.LastChecked, runtime.LastProbeErr = result.Online, &checkedAt, pingErr
	runtime.LatencyMS = result.LatencyMS
	runtime.mu.Unlock()
	var persistErr error
	if result.Online {
		persistErr = m.persistLocked()
	}
	m.mu.Unlock()

	if result.Online {
		m.syncNodeLibrary(ctx, nodeID)
	}
	s.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "online": result.Online})
	if persistErr != nil {
		return result, Err("internal_error")
	}
	return result, nil
}

func (s *Service) ProbeAllNodes(ctx context.Context) ([]NodeProbeResult, *ApiError) {
	m := s.nodes
	ids := []string{}
	if m != nil {
		m.mu.RLock()
		for nodeID, record := range m.records {
			if !record.Revoked {
				ids = append(ids, nodeID)
			}
		}
		m.mu.RUnlock()
	}
	slices.Sort(ids)
	if ctx == nil {
		ctx = s.ctx
	}
	results := make([]NodeProbeResult, len(ids))
	var wg sync.WaitGroup
	for i, nodeID := range ids {
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, nodeProbeTimeout)
			defer cancel()
			results[i], _ = s.ProbeNode(probeCtx, nodeID)
		})
	}
	wg.Wait()
	return slices.DeleteFunc(results, func(result NodeProbeResult) bool { return result.NodeID == "" }), nil
}

func (s *Service) RemoveNodeWithOptions(nodeID string, opts NodeRemoveOptions) *ApiError {
	m := s.nodes
	if m == nil || !validNodeID(nodeID) {
		return Err("invalid_request")
	}
	m.mu.RLock()
	record, ok := m.records[nodeID]
	m.mu.RUnlock()
	if !ok || record.Revoked {
		return Err("not_found")
	}
	if err := m.hub.RevokeNode(nodeID); err != nil {
		return nodeEventError(err)
	}
	m.mu.Lock()
	record = m.records[nodeID]
	record.Revoked = true
	m.records[nodeID] = record
	delete(m.runtimes, nodeID)
	if m.activeViewNode == nodeID {
		m.activeViewNode = LocalNodeID
	}
	err := m.persistLocked()
	m.mu.Unlock()

	var failure *ApiError
	if err != nil {
		failure = Err("internal_error")
	} else if opts.CleanCachedReports {
		_, failure = s.CleanRemoteReportCache(nodeID)
	}
	s.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "record": record})
	s.Bus.Publish("node.tunnel.updated", map[string]any{"node_id": nodeID})
	return failure
}

func (s *Service) GetNodeModelRoots(ctx context.Context, nodeID string) (NodeModelRoots, *ApiError) {
	if s.nodes == nil {
		return NodeModelRoots{}, Err("not_found")
	}
	return s.nodes.getNodeModelRoots(ctx, nodeID)
}

func (s *Service) AddNodeModelRoot(ctx context.Context, nodeID, dirPath string) (NodeModelRoots, *ApiError) {
	return s.changeNodeModelRoot(ctx, nodeID, dirPath, "add")
}

func (s *Service) RemoveNodeModelRoot(ctx context.Context, nodeID, dirPath string) (NodeModelRoots, *ApiError) {
	return s.changeNodeModelRoot(ctx, nodeID, dirPath, "remove")
}

func (s *Service) changeNodeModelRoot(ctx context.Context, nodeID, dirPath, action string) (NodeModelRoots, *ApiError) {
	if !validOpaqueRemotePath(dirPath) {
		return NodeModelRoots{}, Err("invalid_request")
	}
	if s.nodes == nil {
		return NodeModelRoots{}, Err("not_found")
	}
	params := map[string]string{"action": action, "path": dirPath}
	var roots NodeModelRoots
	if err := s.nodes.call(ctx, nodeID, remote.MethodNodeModelRootsSet, params, &roots); err != nil {
		return NodeModelRoots{}, err
	}
	failure := s.nodes.cacheNodeModelRoots(nodeID, roots)
	_, _ = s.nodes.refreshNodeAssets(ctx, nodeID, false)
	return roots, failure
}

// SetNodeWorkspace moves the node download directory; new engines and models go under it.
func (s *Service) SetNodeWorkspace(ctx context.Context, nodeID, dirPath string) (NodeModelRoots, *ApiError) {
	if !validOpaqueRemotePath(dirPath) {
		return NodeModelRoots{}, Err("invalid_request")
	}
	if s.nodes == nil {
		return NodeModelRoots{}, Err("not_found")
	}
	var roots NodeModelRoots
	if err := s.nodes.call(ctx, nodeID, remote.MethodNodeWorkspaceSet, map[string]string{"path": dirPath}, &roots); err != nil {
		return NodeModelRoots{}, err
	}
	failure := s.nodes.cacheNodeModelRoots(nodeID, roots)
	s.nodes.refreshNodeLibraryAssets(ctx, nodeID)
	return roots, failure
}

func (s *Service) StartNodeDownload(ctx context.Context, nodeID string, req NodeDownloadStartRequest) (RemoteDownloadTask, *ApiError) {
	if req.Kind != "model" && req.Kind != "engine" {
		return RemoteDownloadTask{}, Err("invalid_request")
	}
	if s.nodes == nil {
		return RemoteDownloadTask{}, Err("not_found")
	}
	if req.Kind == "engine" && (!req.Upgrade || req.BuildID != "") && (req.Family != "" || req.ReleaseID != "" || req.BuildID != "") {
		if err := s.nodes.fillNodeEngineDownload(nodeID, &req); err != nil {
			return RemoteDownloadTask{}, err
		}
	}
	settings := s.Settings().Effective
	if strings.TrimSpace(req.Source) == "" && !(req.Kind == "engine" && req.InstallMode == "managed_venv") {
		req.Source = settings.DownloadSource
	}
	params := struct {
		NodeDownloadStartRequest
		ProxyOrigin string `json:"proxy_origin,omitempty"`
	}{req, str(settings.DownloadProxy)}
	return s.nodes.callNodeDownload(ctx, nodeID, remote.MethodNodeDownloadStart, params)
}

func (s *Service) CancelNodeDownload(ctx context.Context, nodeID, taskID string) (RemoteDownloadTask, *ApiError) {
	if !validRemoteCacheID(taskID) {
		return RemoteDownloadTask{}, Err("invalid_request")
	}
	if s.nodes == nil {
		return RemoteDownloadTask{}, Err("not_found")
	}
	return s.nodes.callNodeDownload(ctx, nodeID, remote.MethodNodeDownloadCancel, map[string]string{"task_id": taskID})
}

func (m *NodeManager) callNodeDownload(ctx context.Context, nodeID, method string, params any) (RemoteDownloadTask, *ApiError) {
	var raw json.RawMessage
	if err := m.call(ctx, nodeID, method, params, &raw); err != nil {
		return RemoteDownloadTask{}, err
	}
	task, err := decodeNodeDownload(raw)
	if err != nil {
		return RemoteDownloadTask{}, Err("remote_rpc_failed")
	}
	m.ingestRemoteDownload(nodeID, task)
	return task, nil
}

func hasTerminalRemoteDownloadLocked(runtime *RemoteNodeRuntime, taskID string) bool {
	for _, existing := range runtime.Downloads {
		if existing.TaskID == taskID {
			return isTerminalRemoteDownload(existing.State)
		}
	}
	return false
}

func enqueueRemoteDownloadDoneAtSeqLocked(runtime *RemoteNodeRuntime, task RemoteDownloadTask, minSeq uint64) {
	if runtime.completingDownloads == nil {
		runtime.completingDownloads = make(map[string]completingRemoteDownload)
	}
	if prev, exists := runtime.completingDownloads[task.TaskID]; exists {
		prev.task = task
		if minSeq < prev.minScanSeq {
			prev.minScanSeq = minSeq
		}
		runtime.completingDownloads[task.TaskID] = prev
		return
	}
	runtime.completingOrder++
	runtime.completingDownloads[task.TaskID] = completingRemoteDownload{
		task: task, minScanSeq: minSeq, order: runtime.completingOrder,
	}
}

func (m *NodeManager) commitCompletedDownloadsLocked(nodeID string, runtime *RemoteNodeRuntime) {
	if len(runtime.completingDownloads) == 0 {
		return
	}
	var ready []completingRemoteDownload
	for id, entry := range runtime.completingDownloads {
		if entry.minScanSeq <= runtime.appliedAssetsSeq {
			ready = append(ready, entry)
			delete(runtime.completingDownloads, id)
		}
	}
	slices.SortFunc(ready, func(a, b completingRemoteDownload) int {
		if a.order < b.order {
			return -1
		}
		if a.order > b.order {
			return 1
		}
		return 0
	})
	for _, entry := range ready {
		if updated, _ := upsertNodeDownload(runtime, entry.task); updated {
			m.service.Bus.Publish("node.download.updated", map[string]any{"node_id": nodeID, "download": entry.task})
		}
	}
}

func (m *NodeManager) ensureDownloadAssetRefresh(nodeID string, runtime *RemoteNodeRuntime) {
	runtime.mu.Lock()
	if runtime.downloadRefreshQueued || runtime.librarySyncPending > 0 || len(runtime.completingDownloads) == 0 {
		runtime.mu.Unlock()
		return
	}
	runtime.downloadRefreshQueued = true
	runtime.mu.Unlock()

	m.goBackground(func() {
		for {
			var wg sync.WaitGroup
			wg.Go(func() { _, _ = m.refreshNodeDevice(m.service.ctx, nodeID, false) })
			_, assetsErr := m.refreshNodeAssets(m.service.ctx, nodeID, false)
			wg.Wait()

			runtime.mu.Lock()
			if assetsErr != nil || runtime.librarySyncPending > 0 || len(runtime.completingDownloads) == 0 {
				runtime.downloadRefreshQueued = false
				runtime.mu.Unlock()
				return
			}
			runtime.mu.Unlock()
		}
	})
}

func (m *NodeManager) ingestRemoteDownload(nodeID string, task RemoteDownloadTask) {
	if task.State != "done" {
		m.updateNodeDownload(nodeID, task)
		return
	}
	runtime := m.runtime(nodeID)
	if runtime == nil {
		return
	}
	runtime.mu.Lock()
	if hasTerminalRemoteDownloadLocked(runtime, task.TaskID) {
		runtime.mu.Unlock()
		return
	}
	enqueueRemoteDownloadDoneAtSeqLocked(runtime, task, runtime.assetsScanSeq+1)
	runtime.mu.Unlock()
	m.ensureDownloadAssetRefresh(nodeID, runtime)
}

func (s *Service) DeleteNodeAsset(ctx context.Context, nodeID, targetPath, kind string) *ApiError {
	if !validOpaqueRemotePath(targetPath) {
		return Err("invalid_request")
	}
	if s.nodes == nil {
		return Err("not_found")
	}
	params := map[string]string{"target": targetPath}
	if kind != "" {
		params["kind"] = kind
	}
	if err := s.nodes.call(ctx, nodeID, remote.MethodNodeAssetDelete, params, nil); err != nil {
		return err
	}
	s.nodes.refreshNodeLibraryAssets(ctx, nodeID)
	s.Bus.Publish("node.updated", map[string]any{"node_id": nodeID})
	return nil
}
