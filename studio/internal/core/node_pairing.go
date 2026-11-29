package core

import (
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/remote"
	"math"
	"strings"
	"time"
)

// FormatNodeHardwareSummary normalizes human-readable or legacy JSON hardware_summary strings.
func FormatNodeHardwareSummary(raw string, snapshot json.RawMessage) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && !strings.HasPrefix(trimmed, "{") {
		return trimmed
	}
	var parsed map[string]any
	if strings.HasPrefix(trimmed, "{") {
		_ = json.Unmarshal([]byte(trimmed), &parsed)
	}
	if len(parsed) == 0 && len(snapshot) > 0 {
		_ = json.Unmarshal(snapshot, &parsed)
	}
	if len(parsed) == 0 {
		return ""
	}
	var parts []string
	if gpu, ok := parsed["gpu"].(map[string]any); ok {
		if devices, ok := gpu["devices"].([]any); ok && len(devices) > 0 {
			if first, ok := devices[0].(map[string]any); ok {
				name := strings.TrimSpace(anyString(first["name"]))
				if name == "" {
					name = strings.TrimSpace(anyString(first["model"]))
				}
				if name != "" {
					if mib, ok := anyFloat(first["memory_total_mib"]); ok && mib >= 1024 {
						parts = append(parts, fmt.Sprintf("%s %.0fGB", name, math.Round(mib/1024)))
					} else if b, ok := anyFloat(first["memory_total_bytes"]); ok && b >= float64(1<<30) {
						parts = append(parts, fmt.Sprintf("%s %.0fGB", name, math.Round(b/float64(1<<30))))
					} else {
						parts = append(parts, name)
					}
				}
			}
		} else if model := strings.TrimSpace(anyString(gpu["model"])); model != "" {
			parts = append(parts, model)
		}
	}
	if len(parts) == 0 {
		if cpu := strings.TrimSpace(anyString(parsed["cpu_model"])); cpu != "" {
			parts = append(parts, cpu)
		} else if cores, ok := anyFloat(parsed["logical_cpus"]); ok && cores > 0 {
			parts = append(parts, fmt.Sprintf("%.0f CPU", cores))
		}
	}
	if memBytes, ok := anyFloat(parsed["memory_total_bytes"]); ok && memBytes >= float64(1<<30) {
		parts = append(parts, fmt.Sprintf("%.0fGB RAM", math.Round(memBytes/float64(1<<30))))
	}
	return strings.Join(parts, " · ")
}

func anyString(v any) string {
	s, _ := v.(string)
	return s
}

func anyFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func (s *Service) StartNodePairing(ctx context.Context, opts remote.PairingSessionOptions) (remote.PairingSession, *ApiError) {
	if s.nodes == nil {
		return remote.PairingSession{}, Err("not_found")
	}
	u := s.userSettings()
	if strings.TrimSpace(opts.DownloadSource) == "" {
		opts.DownloadSource = NormalizeDownloadSource(u.DownloadSource)
	}
	if strings.TrimSpace(opts.DownloadProxy) == "" {
		opts.DownloadProxy = str(u.DownloadProxy)
	}
	session, err := s.nodes.hub.StartPairingSession(ctx, opts)
	return session, nodeEventError(err)
}

func (s *Service) ActiveNodePairing() (remote.PairingSession, bool) {
	if s.nodes == nil {
		return remote.PairingSession{}, false
	}
	return s.nodes.hub.ActivePairingSession()
}

func (s *Service) CancelNodePairing(code string) *ApiError {
	if s.nodes == nil {
		return Err("not_found")
	}
	return nodeEventError(s.nodes.hub.CancelPairingSession(code))
}

func (s *Service) PendingPairingRequests() []remote.PairingRequest {
	if s.nodes == nil {
		return nil
	}
	return s.nodes.hub.PendingPairingRequests()
}

func (s *Service) DecideNodePairing(decision remote.PairingDecision) (NodeRecord, *ApiError) {
	if s.nodes == nil {
		return NodeRecord{}, Err("not_found")
	}
	credentials, err := s.nodes.hub.DecidePairing(decision)
	if err != nil {
		return NodeRecord{}, nodeEventError(err)
	}
	record, apiErr := s.nodes.registerCredentials(credentials)
	if apiErr == nil {
		s.Bus.Publish("node.updated", map[string]any{"node_id": record.NodeID, "record": record})
	}
	return record, apiErr
}

func (m *NodeManager) registerCredentials(c remote.PairedNodeCredentials) (NodeRecord, *ApiError) {
	if !validNodeID(c.NodeID) {
		return NodeRecord{}, Err("invalid_request")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pairedAt := c.PairedAt
	if pairedAt.IsZero() {
		pairedAt = time.Now().UTC()
	}
	record := NodeRecord{
		NodeID: c.NodeID, DisplayName: strings.TrimSpace(c.DisplayName), Hostname: c.Hostname,
		OS: c.OS, Arch: c.Arch, Platform: c.Platform, CLIVersion: c.CLIVersion,
		HardwareSummary: FormatNodeHardwareSummary(c.HardwareSummary, c.DeviceSnapshot),
		Transport:       NodeTransportMTLS, PairedAt: pairedAt,
	}
	if record.DisplayName == "" {
		record.DisplayName = record.Hostname
	}
	m.records[c.NodeID] = record
	if err := m.persistLocked(); err != nil {
		return NodeRecord{}, Err("internal_error")
	}
	runtime := m.runtimes[c.NodeID]
	if runtime == nil {
		runtime = &RemoteNodeRuntime{NodeID: c.NodeID, CLIUpgrade: CLIUpgradeState{State: CLIUpgradeIdle}}
		m.runtimes[c.NodeID] = runtime
	}
	peer, connected := m.hub.Peer(c.NodeID)
	runtime.mu.Lock()
	runtime.Online = connected && peer != nil && peer.Connected()
	runtime.DeviceSnapshot.Snapshot = append([]byte(nil), c.DeviceSnapshot...)
	runtime.mu.Unlock()
	return record, nil
}

func (s *Service) ParseSSHCommand(raw string) (remote.ParsedSSHCommand, *ApiError) {
	if s.nodes == nil {
		return remote.ParsedSSHCommand{}, Err("not_found")
	}
	parsed, err := s.nodes.hub.ParseSSHCommand(raw)
	return parsed, nodeEventError(err)
}

func safeSSHCommand(parsed remote.ParsedSSHCommand) string {
	target := parsed.Host
	if parsed.User != "" {
		target = parsed.User + "@" + target
	}
	if parsed.Port > 0 && parsed.Port != 22 {
		return fmt.Sprintf("ssh -p %d %s", parsed.Port, target)
	}
	return "ssh " + target
}

func (s *Service) ConnectSSHNode(ctx context.Context, req remote.SSHConnectRequest) (NodeRecord, *ApiError) {
	if s.nodes == nil {
		return NodeRecord{}, Err("not_found")
	}
	u := s.userSettings()
	if strings.TrimSpace(req.DownloadSource) == "" {
		req.DownloadSource = NormalizeDownloadSource(u.DownloadSource)
	}
	if strings.TrimSpace(req.DownloadProxy) == "" {
		req.DownloadProxy = str(u.DownloadProxy)
	}
	parsed, err := s.nodes.hub.ParseSSHCommand(req.Command)
	if err != nil {
		return NodeRecord{}, nodeEventError(err)
	}
	session, err := s.nodes.hub.ConnectSSH(ctx, req)
	if err != nil {
		return NodeRecord{}, nodeEventError(err)
	}
	if !validNodeID(session.NodeID) {
		return NodeRecord{}, Err("invalid_request")
	}
	record := NodeRecord{
		NodeID: session.NodeID, DisplayName: req.DisplayName, Hostname: session.Host,
		Transport: NodeTransportSSH, SSHCommandSafe: safeSSHCommand(parsed), PairedAt: session.ConnectedAt,
	}
	peer, hasPeer := s.nodes.hub.Peer(session.NodeID)
	online := hasPeer && peer != nil && peer.Connected()
	if hasPeer && peer != nil {
		info := peer.Info()
		record.OS, record.Arch, record.Platform = info.OS, info.Arch, info.Platform
		record.CLIVersion, record.HardwareSummary = info.CLIVersion, info.HardwareSummary
	}
	if record.DisplayName == "" {
		record.DisplayName = session.Host
	}
	if record.PairedAt.IsZero() {
		record.PairedAt = time.Now().UTC()
	}
	s.nodes.mu.Lock()
	s.nodes.records[session.NodeID] = record
	runtime := s.nodes.runtimes[session.NodeID]
	if runtime == nil {
		s.nodes.runtimes[session.NodeID] = &RemoteNodeRuntime{NodeID: session.NodeID, Online: online, CLIUpgrade: CLIUpgradeState{State: CLIUpgradeIdle}}
	} else {
		runtime.mu.Lock()
		runtime.Online = online
		runtime.mu.Unlock()
	}
	err = s.nodes.persistLocked()
	s.nodes.mu.Unlock()
	if err != nil {
		return NodeRecord{}, Err("internal_error")
	}
	s.Bus.Publish("node.updated", map[string]any{"node_id": record.NodeID, "record": record})
	return record, nil
}

func (s *Service) PendingHostKeyRequests() []remote.HostKeyRequest {
	if s.nodes == nil {
		return nil
	}
	return s.nodes.hub.PendingHostKeyRequests()
}

func (s *Service) DecideHostKey(decision remote.HostKeyDecision) *ApiError {
	if s.nodes == nil {
		return Err("not_found")
	}
	return nodeEventError(s.nodes.hub.DecideHostKey(decision))
}
