package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/remote"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

func decodeRemoteRecord(raw json.RawMessage, keys []string) (map[string]any, error) {
	var record map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&record); err != nil {
		return nil, err
	}
	for _, key := range keys {
		if payload, ok := record[key]; ok {
			encoded, err := json.Marshal(payload)
			if err != nil {
				return nil, err
			}
			var inner map[string]any
			innerDec := json.NewDecoder(bytes.NewReader(encoded))
			innerDec.UseNumber()
			if err := innerDec.Decode(&inner); err != nil {
				return nil, err
			}
			record = inner
			break
		}
	}
	return record, nil
}

func remoteNumberFloat64(raw any) (float64, bool) {
	switch v := raw.(type) {
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	default:
		return 0, false
	}
}

func normalizeRemoteErrorField(record map[string]any) {
	errStr, ok := record["error"].(string)
	if !ok {
		return
	}
	errStr = strings.TrimSpace(errStr)
	if errStr == "" {
		delete(record, "error")
		return
	}
	apiErr := Err(errStr)
	record["error"] = map[string]any{"code": apiErr.Code, "message": apiErr.Message}
}

func normalizeRemoteTimestampField(record map[string]any, key string) {
	if ts, ok := remoteNumberFloat64(record[key]); ok && ts > 0 {
		record[key] = time.Unix(int64(ts), 0).UTC().Format(time.RFC3339)
	}
}

func decodeRemoteService(raw json.RawMessage) (EngineState, error) {
	record, err := decodeRemoteRecord(raw, []string{"service"})
	if err != nil {
		return EngineState{}, err
	}
	if record["state"] == nil || record["state"] == "" {
		record["state"] = record["status"]
	}
	if record["endpoint"] == nil || record["endpoint"] == "" {
		record["endpoint"] = record["endpoint_url"]
	}
	if record["executable"] == nil || record["executable"] == "" {
		if ep, ok := record["engine_path"].(string); ok && strings.TrimSpace(ep) != "" {
			record["executable"] = strings.TrimSpace(ep)
		}
	}
	normalizeRemoteTimestampField(record, "started_at")
	normalizeRemoteErrorField(record)
	memBytes, hasMemBytes := remoteNumberFloat64(record["memory_bytes"])
	encoded, err := json.Marshal(record)
	if err != nil {
		return EngineState{}, err
	}
	var service EngineState
	if err := json.Unmarshal(encoded, &service); err != nil {
		return EngineState{}, err
	}
	if service.Origin == "" {
		service.Origin = EngineOriginStandalone
	}
	if service.RuntimeMemoryGB == nil && hasMemBytes && memBytes > 0 {
		gb := math.Round((memBytes/(1024.0*1024.0*1024.0))*100) / 100
		if gb <= 0 {
			gb = 0.01
		}
		service.RuntimeMemoryGB = &gb
	}
	return service, nil
}

func decodeRemoteTask(raw json.RawMessage) (RunTask, error) {
	record, err := decodeRemoteRecord(raw, []string{"job", "task"})
	if err != nil {
		return RunTask{}, err
	}
	if record["task_id"] == nil || record["task_id"] == "" {
		record["task_id"] = record["job_id"]
	}
	if record["state"] == nil || record["state"] == "" {
		record["state"] = record["status"]
	}
	switch record["state"] {
	case "finished":
		record["state"] = "done"
	case "error", "blocked", "interrupted":
		record["state"] = "failed"
	}
	normalizeRemoteTimestampField(record, "created_at")
	normalizeRemoteTimestampField(record, "started_at")
	normalizeRemoteTimestampField(record, "finished_at")
	normalizeRemoteErrorField(record)
	encoded, err := json.Marshal(record)
	if err != nil {
		return RunTask{}, err
	}
	var task RunTask
	err = json.Unmarshal(encoded, &task)
	return task, err
}

func decodeRemoteExitNotice(raw json.RawMessage) (ServiceExitNotice, error) {
	record, err := decodeRemoteRecord(raw, []string{"notice", "exit"})
	if err != nil {
		return ServiceExitNotice{}, err
	}
	if modelName, ok := record["model_name"].(string); ok && strings.TrimSpace(modelName) != "" {
		record["model"] = strings.TrimSpace(modelName)
	}
	if engineName, ok := record["engine_name"].(string); ok && strings.TrimSpace(engineName) != "" {
		record["engine"] = strings.TrimSpace(engineName)
	}
	if record["exited_at"] == nil || record["exited_at"] == "" {
		normalizeRemoteTimestampField(record, "finished_at")
		if finishedAt, ok := record["finished_at"].(string); ok && strings.TrimSpace(finishedAt) != "" {
			record["exited_at"] = strings.TrimSpace(finishedAt)
		}
	} else {
		normalizeRemoteTimestampField(record, "exited_at")
	}
	if logTail, ok := record["log_tail"].(string); ok {
		record["log_tail"] = strings.Split(logTail, "\n")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return ServiceExitNotice{}, err
	}
	var notice ServiceExitNotice
	if err := json.Unmarshal(encoded, &notice); err != nil {
		return ServiceExitNotice{}, err
	}
	if notice.Hint == "" && len(notice.LogTail) > 0 {
		notice.Hint = detectServiceExitHint(notice.LogTail)
	}
	return notice, nil
}

func decodeRemoteServices(raw json.RawMessage) ([]EngineState, error) {
	var records []json.RawMessage
	if json.Unmarshal(raw, &records) != nil {
		var envelope struct {
			Services []json.RawMessage `json:"services"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Services == nil {
			return nil, errors.New("invalid remote service list")
		}
		records = envelope.Services
	}
	services := make([]EngineState, 0, len(records))
	for _, rawRecord := range records {
		service, err := decodeRemoteService(rawRecord)
		if err != nil {
			return nil, err
		}
		services = append(services, service)
	}
	return services, nil
}

func (m *NodeManager) syncPeerRuntimeWithHandle(nodeID string, runtime *RemoteNodeRuntime) {
	var assetsErr *ApiError
	defer func() {
		runtime.mu.Lock()
		runtime.librarySyncPending--
		needFollowUp := runtime.librarySyncPending == 0 && assetsErr == nil && len(runtime.completingDownloads) > 0
		runtime.mu.Unlock()
		if needFollowUp {
			m.ensureDownloadAssetRefresh(nodeID, runtime)
		}
	}()
	assetsErr = m.syncPeerRuntime(nodeID)
}

func (m *NodeManager) syncPeerRuntime(nodeID string) *ApiError {
	var raw json.RawMessage
	if err := m.call(m.service.ctx, nodeID, remote.MethodServiceList, map[string]any{}, &raw); err == nil {
		if services, decodeErr := decodeRemoteServices(raw); decodeErr == nil {
			if runtime := m.runtime(nodeID); runtime != nil {
				runtime.mu.Lock()
				online := runtime.Online
				if online {
					runtime.Services = services
				}
				runtime.mu.Unlock()
				if online {
					m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "services": services})
				}
			}
		}
	}
	raw = nil
	if err := m.call(m.service.ctx, nodeID, remote.MethodJobList, map[string]any{}, &raw); err == nil {
		if listed, decodeErr := decodeRemoteJobs(raw); decodeErr == nil {
			if runtime := m.runtime(nodeID); runtime != nil {
				var activeIDs []string
				var reportsToSync []string
				runtime.mu.Lock()
				online := runtime.Online
				if online {
					existingByID := make(map[string]RemoteNodeJob, len(runtime.Jobs))
					for _, prev := range runtime.Jobs {
						existingByID[prev.Task.TaskId] = prev
					}
					merged := make([]RemoteNodeJob, 0, len(listed))
					for _, job := range listed {
						if prev, ok := existingByID[job.Task.TaskId]; ok {
							if job.Progress == nil {
								job.Progress = prev.Progress
							}
							if len(job.Resources) == 0 {
								job.Resources = prev.Resources
							}
							if job.RemoteReportID == "" {
								job.RemoteReportID = prev.RemoteReportID
							}
						}
						normalizeRemoteLiveJobState(&job)
						if !terminal(job.Task.State) {
							activeIDs = append(activeIDs, job.Task.TaskId)
						} else if job.Task.State == "done" && job.RemoteReportID != "" && !m.service.hasCachedRemoteReport(nodeID, job.RemoteReportID) {
							reportsToSync = append(reportsToSync, job.RemoteReportID)
						}
						merged = append(merged, job)
					}
					runtime.Jobs = merged
				}
				runtime.mu.Unlock()
				if online {
					for _, activeID := range activeIDs {
						var progRaw json.RawMessage
						if m.call(m.service.ctx, nodeID, remote.MethodJobProgress, map[string]any{"job_id": activeID}, &progRaw) == nil {
							if fullJob, err := decodeRemoteJob(progRaw); err == nil && fullJob.Task.TaskId != "" {
								runtime.mu.Lock()
								upsertRemoteJob(runtime, fullJob)
								runtime.mu.Unlock()
							}
						}
					}
					for _, repID := range reportsToSync {
						go m.autoSyncJobReport(nodeID, repID)
					}
					m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "jobs": listed})
				}
			}
		}
	}
	return m.syncNodeLibrary(m.service.ctx, nodeID)
}

func (m *NodeManager) refreshNodeLibraryAssets(ctx context.Context, nodeID string) {
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = m.refreshNodeAssets(ctx, nodeID, false) })
	_, _ = m.refreshNodeDevice(ctx, nodeID, false)
	wg.Wait()
}

func (m *NodeManager) syncNodeLibrary(ctx context.Context, nodeID string) *ApiError {
	var rootsWG sync.WaitGroup
	rootsWG.Go(func() { _, _ = m.getNodeModelRoots(ctx, nodeID) })
	m.syncNodeDownloadsWithRefresh(ctx, nodeID, false)
	var devWG sync.WaitGroup
	devWG.Go(func() { _, _ = m.refreshNodeDevice(ctx, nodeID, false) })
	_, assetsErr := m.refreshNodeAssets(ctx, nodeID, false)
	devWG.Wait()
	rootsWG.Wait()
	return assetsErr
}

func (m *NodeManager) getNodeModelRoots(ctx context.Context, nodeID string) (NodeModelRoots, *ApiError) {
	var roots NodeModelRoots
	if err := m.call(ctx, nodeID, remote.MethodNodeModelRootsGet, struct{}{}, &roots); err != nil {
		return NodeModelRoots{}, err
	}
	return roots, m.cacheNodeModelRoots(nodeID, roots)
}

func (m *NodeManager) cacheNodeModelRoots(nodeID string, roots NodeModelRoots) *ApiError {
	if !validOpaqueRemotePath(roots.PrimaryRoot) || (roots.WorkspaceRoot != "" && !validOpaqueRemotePath(roots.WorkspaceRoot)) {
		return Err("remote_rpc_failed")
	}
	m.mu.Lock()
	record, ok := m.records[nodeID]
	if !ok || record.Revoked {
		m.mu.Unlock()
		return Err("not_found")
	}
	record.ModelsRoot, record.ExtraModelsRoots = roots.PrimaryRoot, slices.Clone(roots.ExtraRoots)
	record.WorkspaceRoot = roots.WorkspaceRoot
	m.records[nodeID] = record
	err := m.persistLocked()
	m.mu.Unlock()
	if err != nil {
		return Err("internal_error")
	}
	m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "record": record})
	return nil
}

func decodeNodeDownload(raw json.RawMessage) (RemoteDownloadTask, error) {
	var task RemoteDownloadTask
	if err := decodeNodePayload(raw, []string{"download"}, &task); err != nil {
		return RemoteDownloadTask{}, err
	}
	if task.TaskID == "" {
		return RemoteDownloadTask{}, errors.New("missing remote download task ID")
	}
	return task, nil
}

func (m *NodeManager) fetchNodeDownloads(ctx context.Context, nodeID string) ([]RemoteDownloadTask, bool) {
	var raw json.RawMessage
	if m.call(ctx, nodeID, remote.MethodNodeDownloadList, struct{}{}, &raw) != nil {
		return nil, false
	}
	var tasks []RemoteDownloadTask
	if decodeNodePayload(raw, []string{"downloads"}, &tasks) != nil {
		return nil, false
	}
	return tasks, true
}

func (m *NodeManager) currentDownloadTouchSeq(nodeID string) uint64 {
	runtime := m.runtime(nodeID)
	if runtime == nil {
		return 0
	}
	runtime.mu.RLock()
	defer runtime.mu.RUnlock()
	return runtime.downloadTouchSeq
}

func (m *NodeManager) syncNodeDownloads(ctx context.Context, nodeID string) {
	m.syncNodeDownloadsWithRefresh(ctx, nodeID, true)
}

func (m *NodeManager) syncNodeDownloadsWithRefresh(ctx context.Context, nodeID string, triggerRefresh bool) {
	beforeFetchSeq := m.currentDownloadTouchSeq(nodeID)
	if tasks, ok := m.fetchNodeDownloads(ctx, nodeID); ok {
		m.applyNodeDownloadList(nodeID, tasks, beforeFetchSeq, triggerRefresh)
	}
}

func (m *NodeManager) applyNodeDownloadList(nodeID string, tasks []RemoteDownloadTask, beforeFetchSeq uint64, triggerRefresh bool) {
	seen := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if task.TaskID != "" {
			seen[task.TaskID] = true
		}
	}
	runtime := m.runtime(nodeID)
	if runtime == nil {
		return
	}
	runtime.mu.Lock()
	minSeq := runtime.assetsScanSeq + 1
	for _, task := range tasks {
		if task.TaskID == "" {
			continue
		}
		if task.State == "done" {
			if hasTerminalRemoteDownloadLocked(runtime, task.TaskID) {
				delete(runtime.completingDownloads, task.TaskID)
				upsertNodeDownload(runtime, task)
			} else {
				enqueueRemoteDownloadDoneAtSeqLocked(runtime, task, minSeq)
			}
			continue
		}
		if isTerminalRemoteDownload(task.State) {
			delete(runtime.completingDownloads, task.TaskID)
		}
		upsertNodeDownload(runtime, task)
	}
	kept := runtime.Downloads[:0]
	for _, existing := range runtime.Downloads {
		_, completing := runtime.completingDownloads[existing.TaskID]
		if seen[existing.TaskID] || completing || isTerminalRemoteDownload(existing.State) || runtime.downloadTouched[existing.TaskID] > beforeFetchSeq {
			kept = append(kept, existing)
		} else {
			delete(runtime.downloadTouched, existing.TaskID)
		}
	}
	runtime.Downloads = kept
	needsRefresh := triggerRefresh && len(runtime.completingDownloads) > 0
	runtime.mu.Unlock()
	m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID})
	if needsRefresh {
		m.ensureDownloadAssetRefresh(nodeID, runtime)
	}
}

func isTerminalRemoteDownload(state string) bool {
	return state == "done" || state == "failed" || state == "cancelled"
}

func (m *NodeManager) updateNodeDownload(nodeID string, task RemoteDownloadTask) {
	runtime := m.runtime(nodeID)
	if runtime == nil {
		return
	}
	runtime.mu.Lock()
	if isTerminalRemoteDownload(task.State) {
		delete(runtime.completingDownloads, task.TaskID)
	}
	updated, completed := upsertNodeDownload(runtime, task)
	if updated {
		m.service.Bus.Publish("node.download.updated", map[string]any{"node_id": nodeID, "download": task})
	}
	runtime.mu.Unlock()
	if completed {
		m.goBackground(func() { m.refreshNodeLibraryAssets(m.service.ctx, nodeID) })
	}
}

// An RPC reply may arrive after its progress event. Keep completed tasks and
// avoid replacing progress with a queued task from the start reply.
func upsertNodeDownload(runtime *RemoteNodeRuntime, task RemoteDownloadTask) (updated, completed bool) {
	touch := func() {
		if runtime.downloadTouched == nil {
			runtime.downloadTouched = make(map[string]uint64)
		}
		runtime.downloadTouchSeq++
		runtime.downloadTouched[task.TaskID] = runtime.downloadTouchSeq
	}
	_, completing := runtime.completingDownloads[task.TaskID]
	for i, previous := range runtime.Downloads {
		if previous.TaskID != task.TaskID {
			continue
		}
		if completing && !isTerminalRemoteDownload(task.State) {
			return false, false
		}
		if previous.State != task.State &&
			(previous.State == "done" || previous.State == "failed" || previous.State == "cancelled" || task.State == "queued") {
			return false, false
		}
		runtime.Downloads[i] = task
		touch()
		return true, task.State == "done" && previous.State != "done"
	}
	runtime.Downloads = append(runtime.Downloads, task)
	touch()
	return true, task.State == "done"
}
