package core

import (
	"encoding/json"
	"inferyard/studio/internal/remote"
	"net"
	"net/netip"
	"time"
)

func (m *NodeManager) listen(events <-chan remote.HubEvent) {
	for {
		select {
		case <-m.done:
			return
		case <-m.service.ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			m.handleEvent(event)
		}
	}
}

func (m *NodeManager) handleEvent(event remote.HubEvent) {
	switch event.Type {
	case remote.HubEventPairingRequested:
		m.service.Bus.Publish("node.pairing_requested", map[string]any{"node_id": event.NodeID, "request": event.Pairing})
	case remote.HubEventPairingResolved:
		m.service.Bus.Publish("node.pairing_resolved", map[string]any{"node_id": event.NodeID, "request": event.Pairing, "reason": event.Reason})
	case remote.HubEventPeerConnected:
		if event.Peer != nil {
			m.peerConnected(*event.Peer)
		}
	case remote.HubEventPeerDisconnected:
		m.peerDisconnected(event.NodeID)
	case remote.HubEventPeerEvent:
		m.handlePeerEvent(event)
	case remote.HubEventTunnelOpened, remote.HubEventTunnelClosed:
		m.refreshTunnels(event.NodeID, event.Tunnel)
	}
}

func (m *NodeManager) peerConnected(info remote.NodePeerInfo) {
	if !validNodeID(info.NodeID) {
		return
	}
	now := time.Now().UTC()
	m.mu.Lock()
	record := m.records[info.NodeID]
	if record.Revoked {
		m.mu.Unlock()
		return
	}
	record.NodeID, record.Hostname = info.NodeID, info.Hostname
	if record.DisplayName == "" {
		record.DisplayName = info.Hostname
	}
	record.OS, record.Arch, record.Platform = info.OS, info.Arch, info.Platform
	record.CLIVersion = info.CLIVersion
	if summary := FormatNodeHardwareSummary(info.HardwareSummary, info.DeviceSnapshot); summary != "" {
		record.HardwareSummary = summary
	}
	record.Transport, record.LastSeenAt = info.Transport, &now
	record.LastRemoteAddr = info.RemoteAddr
	record.NetworkHint = nodeNetworkHint(info.RemoteAddr)
	record.AutostartInstalled = &info.AutostartInstalled
	if record.Transport == "" {
		record.Transport = NodeTransportMTLS
	}
	if record.PairedAt.IsZero() {
		record.PairedAt = now
	}
	runtime := m.runtimes[info.NodeID]
	if runtime == nil {
		runtime = restoreNodeRuntime(record)
		m.runtimes[info.NodeID] = runtime
	}
	startSync := !m.closed
	runtime.mu.Lock()
	runtime.Online = true
	runtime.LastProbeErr = nil
	if startSync {
		runtime.librarySyncPending++
	}
	if isDeviceSnapshot(info.DeviceSnapshot) {
		setNodeDeviceSnapshot(&record, runtime, info.DeviceSnapshot, now.Format(time.RFC3339Nano))
	}
	runtime.mu.Unlock()
	m.records[info.NodeID] = record
	err := m.persistLocked()
	if startSync {
		m.bg.Add(1)
	}
	m.mu.Unlock()
	if err == nil {
		m.service.Bus.Publish("node.updated", map[string]any{"node_id": info.NodeID, "record": record})
	}
	if startSync {
		go func() {
			defer m.bg.Done()
			m.syncPeerRuntimeWithHandle(info.NodeID, runtime)
		}()
	}
}

var tailscaleNodeNetwork = netip.MustParsePrefix("100.64.0.0/10")

func nodeNetworkHint(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	ip = ip.Unmap()
	switch {
	case tailscaleNodeNetwork.Contains(ip):
		return "Tailscale"
	case ip.IsPrivate() || ip.IsLoopback():
		return "LAN"
	default:
		return ""
	}
}

func setNodeDeviceSnapshot(record *NodeRecord, runtime *RemoteNodeRuntime, snapshot json.RawMessage, captured string) {
	raw := append(json.RawMessage(nil), snapshot...)
	record.CachedDeviceSnapshot, record.CachedDeviceCapturedAt = raw, &captured
	runtime.DeviceSnapshot = DeviceResponse{Snapshot: raw, CapturedAt: &captured}
}

func (m *NodeManager) cacheNodeDevice(nodeID string, snapshot json.RawMessage, startedAt time.Time, refreshSeq uint64) *ApiError {
	m.mu.Lock()
	defer m.mu.Unlock()
	runtime := m.runtimes[nodeID]
	if runtime == nil {
		return Err("not_found")
	}
	record := m.records[nodeID]
	runtime.mu.Lock()
	if (refreshSeq > 0 && refreshSeq < runtime.appliedDeviceSeq) || newerNodeSnapshot(runtime.DeviceSnapshot.CapturedAt, startedAt) {
		runtime.mu.Unlock()
		return nil
	}
	if refreshSeq > runtime.appliedDeviceSeq {
		runtime.appliedDeviceSeq = refreshSeq
	}
	setNodeDeviceSnapshot(&record, runtime, snapshot, startedAt.Format(time.RFC3339Nano))
	runtime.mu.Unlock()
	m.records[nodeID] = record
	if m.persistLocked() != nil {
		return Err("internal_error")
	}
	return nil
}

func (m *NodeManager) peerDisconnected(nodeID string) {
	m.mu.RLock()
	runtime := m.runtimes[nodeID]
	m.mu.RUnlock()
	if runtime == nil {
		return
	}
	runtime.mu.Lock()
	runtime.Online, runtime.Refreshing = false, false
	runtime.mu.Unlock()
	m.service.Bus.Publish("node.updated", map[string]any{"node_id": nodeID, "online": false})
}

func decodeNodePayload(raw json.RawMessage, keys []string, out any) error {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) == nil {
		for _, key := range keys {
			if payload, ok := envelope[key]; ok && len(payload) > 0 && string(payload) != "null" {
				return json.Unmarshal(payload, out)
			}
		}
	}
	return json.Unmarshal(raw, out)
}

func (m *NodeManager) runtime(nodeID string) *RemoteNodeRuntime {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.runtimes[nodeID]
}

func (m *NodeManager) handlePeerEvent(event remote.HubEvent) {
	runtime := m.runtime(event.NodeID)
	if runtime == nil {
		return
	}
	switch event.EventName {
	case remote.EventServiceUpdated:
		if service, err := decodeRemoteService(event.Payload); err == nil {
			m.publishServiceUpdate(event.NodeID, service, "", "")
		}
	case remote.EventServiceExited:
		if record, err := decodeRemoteRecord(event.Payload, []string{"notice", "exit", "service"}); err == nil {
			if crashed, hasCrashed := record["crashed"].(bool); (hasCrashed && !crashed) || record["status"] == "stopped" || record["state"] == "stopped" {
				if service, svcErr := decodeRemoteService(event.Payload); svcErr == nil {
					m.publishServiceUpdate(event.NodeID, service, "", "")
				}
				return
			}
		}
		notice, err := decodeRemoteExitNotice(event.Payload)
		if err != nil {
			notice = ServiceExitNotice{LogTail: []string{string(event.Payload)}}
		}
		if notice.ID == "" {
			notice.ID = uuid()
		}
		runtime.mu.Lock()
		for i := range runtime.Services {
			if runtime.Services[i].ServiceID == notice.ServiceID {
				if notice.PresetName == "" {
					notice.PresetName = runtime.Services[i].PresetName
				}
				if notice.RequestedPort == 0 && runtime.Services[i].RequestedPort > 0 {
					notice.RequestedPort = runtime.Services[i].RequestedPort
				}
				runtime.Services[i].State = "exited"
			}
		}
		runtime.ExitNotices = append([]ServiceExitNotice{notice}, runtime.ExitNotices...)
		runtime.mu.Unlock()
		m.service.Bus.Publish("node.service.exited", map[string]any{"node_id": event.NodeID, "notice": notice})
	case remote.EventJobUpdated:
		job, err := decodeRemoteJob(event.Payload)
		if err != nil || job.Task.TaskId == "" {
			return
		}
		runtime.mu.Lock()
		prevState, reportID := upsertRemoteJob(runtime, job)
		runtime.mu.Unlock()
		m.service.Bus.Publish("node.job.updated", map[string]any{"node_id": event.NodeID, "job": job.Task})
		if job.Task.State == "done" && reportID != "" && prevState != "done" {
			go m.autoSyncJobReport(event.NodeID, reportID)
		}
	case remote.EventJobProgress:
		m.updateRemoteJobProgress(runtime, event)
	case remote.EventDeviceUpdated:
		var snapshot json.RawMessage
		if decodeNodePayload(event.Payload, []string{"snapshot", "device"}, &snapshot) != nil || !isDeviceSnapshot(snapshot) {
			return
		}
		if m.cacheNodeDevice(event.NodeID, snapshot, time.Now().UTC(), 0) == nil {
			m.service.Bus.Publish("node.updated", map[string]any{"node_id": event.NodeID, "device": snapshot})
		}
	case remote.EventDownloadUpdated:
		task, err := decodeNodeDownload(event.Payload)
		if err == nil {
			m.ingestRemoteDownload(event.NodeID, task)
		}
	}
}

func (m *NodeManager) publishServiceUpdate(nodeID string, service EngineState, clearExitModel, clearExitEngine string) {
	if runtime := m.runtime(nodeID); runtime != nil {
		runtime.mu.Lock()
		upsertRemoteService(runtime, service)
		if clearExitModel != "" || clearExitEngine != "" {
			kept := runtime.ExitNotices[:0]
			for _, n := range runtime.ExitNotices {
				if n.ServiceID == service.ServiceID || (n.Model == clearExitModel && n.Engine == clearExitEngine) {
					continue
				}
				kept = append(kept, n)
			}
			runtime.ExitNotices = kept
		}
		runtime.mu.Unlock()
	}
	m.service.Bus.Publish("node.service.updated", map[string]any{"node_id": nodeID, "service": service})
}

func (m *NodeManager) publishJobUpdates(nodeID string, jobs ...RemoteNodeJob) {
	if runtime := m.runtime(nodeID); runtime != nil {
		runtime.mu.Lock()
		for _, job := range jobs {
			upsertRemoteJob(runtime, job)
		}
		runtime.mu.Unlock()
	}
	for _, job := range jobs {
		m.service.Bus.Publish("node.job.updated", map[string]any{"node_id": nodeID, "job": job.Task})
	}
}

func upsertRemoteService(runtime *RemoteNodeRuntime, service EngineState) {
	for i := range runtime.Services {
		if runtime.Services[i].ServiceID == service.ServiceID {
			if service.PresetName == "" && runtime.Services[i].PresetName != "" && runtime.Services[i].ContextSize == service.ContextSize {
				service.PresetName = runtime.Services[i].PresetName
			}
			if service.RequestedPort == 0 && runtime.Services[i].RequestedPort > 0 && (service.Port == 0 || runtime.Services[i].RequestedPort == service.Port) {
				service.RequestedPort = runtime.Services[i].RequestedPort
			}
			runtime.Services[i] = service
			return
		}
	}
	runtime.Services = append(runtime.Services, service)
}

func upsertRemoteJob(runtime *RemoteNodeRuntime, job RemoteNodeJob) (prevState string, reportID string) {
	for i := range runtime.Jobs {
		if runtime.Jobs[i].Task.TaskId == job.Task.TaskId {
			prevState = runtime.Jobs[i].Task.State
			if job.Progress != nil {
				runtime.Jobs[i].Progress = clone(job.Progress)
			}
			if len(job.Resources) > 0 {
				runtime.Jobs[i].Resources = appendResources(nil, job.Resources)
			}
			if job.RemoteReportID != "" {
				runtime.Jobs[i].RemoteReportID = job.RemoteReportID
			}
			if job.Completeness != "" {
				runtime.Jobs[i].Completeness = job.Completeness
			}
			runtime.Jobs[i].Task = job.Task
			normalizeRemoteLiveJobState(&runtime.Jobs[i])
			return prevState, runtime.Jobs[i].RemoteReportID
		}
	}
	if len(job.Resources) > 0 {
		job.Resources = appendResources(nil, job.Resources)
	}
	runtime.Jobs = append([]RemoteNodeJob{job}, runtime.Jobs...)
	return "", job.RemoteReportID
}

func (m *NodeManager) updateRemoteJobProgress(runtime *RemoteNodeRuntime, event remote.HubEvent) {
	var payload struct {
		JobID     string           `json:"job_id"`
		TaskID    string           `json:"task_id"`
		RunID     string           `json:"run_id"`
		Progress  *RunProgress     `json:"progress"`
		Resources []ResourceSample `json:"resources"`
	}
	if json.Unmarshal(event.Payload, &payload) != nil || (payload.Progress == nil && len(payload.Resources) == 0) {
		return
	}
	jobID := payload.JobID
	if jobID == "" {
		jobID = payload.TaskID
	}
	runtime.mu.Lock()
	for i := range runtime.Jobs {
		if runtime.Jobs[i].Task.TaskId == jobID {
			if payload.Progress != nil {
				runtime.Jobs[i].Progress = clone(payload.Progress)
				normalizeRemoteLiveJobState(&runtime.Jobs[i])
			}
			if len(payload.Resources) > 0 {
				runtime.Jobs[i].Resources = appendResources(runtime.Jobs[i].Resources, payload.Resources)
			}
			if payload.RunID != "" {
				runID := payload.RunID
				runtime.Jobs[i].Task.RunId = &runID
			}
		}
	}
	runtime.mu.Unlock()
	m.service.Bus.Publish("node.job.updated", map[string]any{"node_id": event.NodeID, "job_id": jobID, "progress": payload.Progress})
}

func (m *NodeManager) autoSyncJobReport(nodeID, remoteReportID string) {
	if m.service == nil || remoteReportID == "" {
		return
	}
	_, _ = m.service.SyncNodeReport(m.service.ctx, nodeID, remoteReportID)
}

func (m *NodeManager) refreshTunnels(nodeID string, tunnel *remote.TunnelInfo) {
	if nodeID == "" && tunnel != nil {
		nodeID = tunnel.NodeID
	}
	if runtime := m.runtime(nodeID); runtime != nil {
		all := m.hub.Tunnels()
		filtered := make([]remote.TunnelInfo, 0, len(all))
		for _, item := range all {
			if item.NodeID == nodeID {
				filtered = append(filtered, item)
			}
		}
		runtime.mu.Lock()
		runtime.Tunnels = filtered
		runtime.mu.Unlock()
	}
	m.service.Bus.Publish("node.tunnel.updated", map[string]any{"node_id": nodeID, "tunnel": tunnel})
}
