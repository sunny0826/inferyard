package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/remote"
	"slices"
	"strings"
	"sync"
	"time"
)

func decodeRemoteRecord(raw json.RawMessage, keys []string) (map[string]any, error) {
	var record map[string]any
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	for _, key := range keys {
		if payload, ok := record[key]; ok {
			encoded, err := json.Marshal(payload)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(encoded, &record); err != nil {
				return nil, err
			}
			break
		}
	}
	return record, nil
}

func decodeRemoteService(raw json.RawMessage) (EngineState, error) {
	record, err := decodeRemoteRecord(raw, []string{"service"})
	if err != nil {
		return EngineState{}, err
	}
	if record["state"] == nil || record["state"] == "" {
		record["state"] = record["status"]
	}
	if startedAt, ok := record["started_at"].(float64); ok {
		record["started_at"] = time.Unix(int64(startedAt), 0).UTC().Format(time.RFC3339)
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return EngineState{}, err
	}
	var service EngineState
	err = json.Unmarshal(encoded, &service)
	return service, err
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
	if logTail, ok := record["log_tail"].(string); ok {
		record["log_tail"] = strings.Split(logTail, "\n")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return ServiceExitNotice{}, err
	}
	var notice ServiceExitNotice
	err = json.Unmarshal(encoded, &notice)
	return notice, err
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

func (m *NodeManager) syncPeerRuntime(nodeID string) {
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
		if tasks, decodeErr := decodeRemoteTasks(raw); decodeErr == nil {
			if runtime := m.runtime(nodeID); runtime != nil {
				jobs := make([]RemoteNodeJob, len(tasks))
				for i, task := range tasks {
					jobs[i] = RemoteNodeJob{Task: task}
				}
				runtime.mu.Lock()
				online := runtime.Online
				if online {
					runtime.Jobs = jobs
				}
				runtime.mu.Unlock()
				if online {
					m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "jobs": jobs})
				}
			}
		}
	}
	m.syncNodeLibrary(m.service.ctx, nodeID)
}

func (m *NodeManager) refreshNodeLibraryAssets(ctx context.Context, nodeID string) {
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = m.refreshNodeAssets(ctx, nodeID, false) })
	_, _ = m.refreshNodeDevice(ctx, nodeID, false)
	wg.Wait()
}

func (m *NodeManager) syncNodeLibrary(ctx context.Context, nodeID string) {
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = m.getNodeModelRoots(ctx, nodeID) })
	wg.Go(func() { m.syncNodeDownloads(ctx, nodeID) })
	m.refreshNodeLibraryAssets(ctx, nodeID)
	wg.Wait()
}

func (m *NodeManager) getNodeModelRoots(ctx context.Context, nodeID string) (NodeModelRoots, *ApiError) {
	var roots NodeModelRoots
	if err := m.call(ctx, nodeID, remote.MethodNodeModelRootsGet, struct{}{}, &roots); err != nil {
		return NodeModelRoots{}, err
	}
	return roots, m.cacheNodeModelRoots(nodeID, roots)
}

func (m *NodeManager) cacheNodeModelRoots(nodeID string, roots NodeModelRoots) *ApiError {
	if !validOpaqueRemotePath(roots.PrimaryRoot) {
		return Err("remote_rpc_failed")
	}
	m.mu.Lock()
	record, ok := m.records[nodeID]
	if !ok || record.Revoked {
		m.mu.Unlock()
		return Err("not_found")
	}
	record.ModelsRoot, record.ExtraModelsRoots = roots.PrimaryRoot, slices.Clone(roots.ExtraRoots)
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

func (m *NodeManager) syncNodeDownloads(ctx context.Context, nodeID string) {
	var raw json.RawMessage
	if err := m.call(ctx, nodeID, remote.MethodNodeDownloadList, struct{}{}, &raw); err != nil {
		return
	}
	var tasks []RemoteDownloadTask
	if decodeNodePayload(raw, []string{"downloads"}, &tasks) != nil {
		return
	}
	seen := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if task.TaskID != "" {
			seen[task.TaskID] = true
		}
	}
	if runtime := m.runtime(nodeID); runtime != nil {
		runtime.mu.Lock()
		for _, task := range tasks {
			if task.TaskID != "" {
				upsertNodeDownload(runtime, task)
			}
		}
		kept := runtime.Downloads[:0]
		for _, existing := range runtime.Downloads {
			if seen[existing.TaskID] || isTerminalRemoteDownload(existing.State) {
				kept = append(kept, existing)
			}
		}
		runtime.Downloads = kept
		runtime.mu.Unlock()
		m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID})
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
	updated, completed := upsertNodeDownload(runtime, task)
	runtime.mu.Unlock()
	if updated {
		m.service.Bus.Publish("node.download.updated", map[string]any{"node_id": nodeID, "download": task})
	}
	if completed {
		m.goBackground(func() { m.refreshNodeLibraryAssets(m.service.ctx, nodeID) })
	}
}

// An RPC reply may arrive after its progress event. Keep completed tasks and
// avoid replacing progress with a queued task from the start reply.
func upsertNodeDownload(runtime *RemoteNodeRuntime, task RemoteDownloadTask) (updated, completed bool) {
	for i, previous := range runtime.Downloads {
		if previous.TaskID != task.TaskID {
			continue
		}
		if previous.State != task.State &&
			(previous.State == "done" || previous.State == "failed" || previous.State == "cancelled" || task.State == "queued") {
			return false, false
		}
		runtime.Downloads[i] = task
		return true, task.State == "done" && previous.State != "done"
	}
	runtime.Downloads = append(runtime.Downloads, task)
	return true, task.State == "done"
}
