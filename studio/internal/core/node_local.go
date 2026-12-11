package core

import (
	"context"
	"inferyard/studio/internal/remote"
	"os"
	goruntime "runtime"
	"strings"
	"time"
)

func (s *Service) localNodeName() string {
	if s.nodes != nil {
		s.nodes.mu.RLock()
		name := s.nodes.localDisplayName
		s.nodes.mu.RUnlock()
		if name != "" {
			return name
		}
	}
	return LocalNodeID
}

func (s *Service) localNodeRecord() NodeRecord {
	hostname, _ := os.Hostname()
	return NodeRecord{
		NodeID: LocalNodeID, DisplayName: s.localNodeName(), Hostname: hostname,
		OS: goruntime.GOOS, Arch: goruntime.GOARCH, Platform: goruntime.GOOS + "/" + goruntime.GOARCH,
		CLIVersion: str(builtinCLIProbe().Version), Transport: NodeTransportLocal, PairedAt: time.Now().UTC(),
	}
}

func envStateToCLIUpgrade(env EnvironmentState) CLIUpgradeState {
	return CLIUpgradeState{Seq: env.Seq, State: CLIUpgradeIdle, TargetVersion: env.TargetVersion}
}

func (s *Service) localNodeSnapshot() NodeSnapshot {
	tasks := s.RunTasks()
	jobs := make([]RemoteNodeJob, len(tasks))
	for i, task := range tasks {
		jobs[i] = RemoteNodeJob{Task: task}
	}
	device, assets := s.Device(), s.Assets()
	return NodeSnapshot{
		Record: s.localNodeRecord(), Online: true, Refreshing: device.Refreshing || assets.AssetsRefreshing,
		DeviceSnapshot: device, AssetsSnapshot: assets, Services: s.ManagedServices(),
		ExitNotices: s.ExitedServiceNotices(), Jobs: jobs, Tunnels: []remote.TunnelInfo{}, CLIUpgrade: envStateToCLIUpgrade(s.EnvironmentStatus()),
	}
}

func (s *Service) Node(nodeID string) (NodeSnapshot, *ApiError) {
	if nodeID == LocalNodeID {
		return s.localNodeSnapshot(), nil
	}
	if s.nodes == nil || !validNodeID(nodeID) {
		return NodeSnapshot{}, Err("not_found")
	}
	s.nodes.mu.RLock()
	rt, record := s.nodes.runtimes[nodeID], s.nodes.records[nodeID]
	s.nodes.mu.RUnlock()
	if rt == nil || record.Revoked {
		return NodeSnapshot{}, Err("not_found")
	}
	snapshot := snapshotRemoteRuntime(rt)
	snapshot.Record = record
	s.nodes.enrichNodeSnapshot(&snapshot)
	return snapshot, nil
}

func (s *Service) ActiveViewNodeID() string {
	if s.nodes == nil {
		return LocalNodeID
	}
	s.nodes.mu.RLock()
	defer s.nodes.mu.RUnlock()
	return s.nodes.activeViewNode
}

func (s *Service) SetActiveViewNodeID(nodeID string) *ApiError {
	if _, err := s.Node(nodeID); err != nil {
		return err
	}
	if s.nodes != nil {
		s.nodes.mu.Lock()
		s.nodes.activeViewNode = nodeID
		s.nodes.mu.Unlock()
	}
	return nil
}

func (s *Service) Tunnels() []remote.TunnelInfo {
	if s.nodes == nil {
		return nil
	}
	tunnels := s.nodes.hub.Tunnels()
	s.nodes.mu.RLock()
	defer s.nodes.mu.RUnlock()
	for i := range tunnels {
		if name := s.nodes.records[tunnels[i].NodeID].DisplayName; name != "" {
			tunnels[i].NodeName = name
		}
	}
	return tunnels
}

func (s *Service) OpenNodeTunnel(ctx context.Context, req remote.OpenTunnelRequest) (remote.TunnelInfo, *ApiError) {
	if s.nodes == nil || !validNodeID(req.NodeID) {
		return remote.TunnelInfo{}, Err("invalid_request")
	}
	if _, err := s.nodes.peer(req.NodeID); err != nil {
		return remote.TunnelInfo{}, err
	}
	if strings.TrimSpace(req.NodeName) == "" {
		s.nodes.mu.RLock()
		req.NodeName = s.nodes.records[req.NodeID].DisplayName
		s.nodes.mu.RUnlock()
	}
	tunnel, err := s.nodes.hub.OpenTunnel(ctx, req)
	return tunnel, nodeEventError(err)
}

func (s *Service) CloseNodeTunnel(tunnelID string) *ApiError {
	if s.nodes == nil || strings.TrimSpace(tunnelID) == "" {
		return Err("invalid_request")
	}
	return nodeEventError(s.nodes.hub.CloseTunnel(tunnelID))
}
