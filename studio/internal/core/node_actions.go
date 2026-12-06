package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/remote"
	"strings"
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
	params := map[string]any{"service_id": serviceID}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodServiceStop, params, &raw); err != nil {
		return EngineState{}, err
	}
	service := EngineState{ServiceID: serviceID, State: "stopping"}
	if len(raw) > 0 {
		var err error
		if service, err = decodeRemoteService(raw); err != nil {
			return EngineState{}, Err("remote_rpc_failed")
		}
	}
	if service.ServiceID == "" {
		service.ServiceID = serviceID
	}
	if service.State == "" {
		service.State = "stopping"
	}
	s.nodes.publishServiceUpdate(nodeID, service, "", "")
	return service, nil
}

func (s *Service) GetNodeServiceLogs(ctx context.Context, nodeID, serviceID string, maxLines int) (string, *ApiError) {
	if s.nodes == nil || strings.TrimSpace(serviceID) == "" {
		return "", Err("invalid_request")
	}
	params := map[string]any{"service_id": serviceID, "max_lines": maxLines}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodServiceLogs, params, &raw); err != nil {
		return "", err
	}
	var response struct {
		Logs string `json:"logs"`
		Log  string `json:"log"`
		Text string `json:"text"`
	}
	if err := decodeNodePayload(raw, nil, &response); err == nil {
		if response.Logs != "" {
			return response.Logs, nil
		}
		if response.Log != "" {
			return response.Log, nil
		}
		return response.Text, nil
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
			if err := json.Unmarshal(payload, &records); err == nil && records != nil {
				return records, nil
			}
		}
	}
	return nil, errors.New("invalid remote list")
}

func decodeRemoteTasks(raw json.RawMessage) ([]RunTask, error) {
	records, err := decodeRemoteRawList(raw, "jobs", "tasks")
	if err != nil {
		task, singleErr := decodeRemoteTask(raw)
		if singleErr != nil {
			return nil, singleErr
		}
		return []RunTask{task}, nil
	}
	tasks := make([]RunTask, 0, len(records))
	for _, record := range records {
		task, err := decodeRemoteTask(record)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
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

func (s *Service) CancelNodeBenchmark(ctx context.Context, nodeID, jobID string) (RunTask, *ApiError) {
	if s.nodes == nil || strings.TrimSpace(jobID) == "" {
		return RunTask{}, Err("invalid_request")
	}
	var raw json.RawMessage
	params := map[string]any{"job_id": jobID}
	if err := s.nodes.call(ctx, nodeID, remote.MethodJobCancel, params, &raw); err != nil {
		return RunTask{}, err
	}
	tasks, err := decodeRemoteTasks(raw)
	if err != nil || len(tasks) != 1 {
		return RunTask{}, Err("remote_rpc_failed")
	}
	s.nodes.publishJobUpdates(nodeID, RemoteNodeJob{Task: tasks[0]})
	return tasks[0], nil
}
