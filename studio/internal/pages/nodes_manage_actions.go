package pages

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func extractNodeHardware(snapshot deviceObject) deviceObject {
	if snapshot == nil {
		return nil
	}
	if hw := snapshot.object("hardware"); len(hw) > 0 {
		return hw
	}
	return snapshot
}

func (s *viewState) effectiveNodeSnapshot(node core.NodeSnapshot) core.NodeSnapshot {
	if node.Record.NodeID != core.LocalNodeID {
		return node
	}
	if len(node.DeviceSnapshot.Snapshot) == 0 && len(s.device.Snapshot) > 0 {
		node.DeviceSnapshot = s.device
	}
	if len(node.Services) == 0 && len(s.managedServices) > 0 {
		node.Services = s.managedServices
	}
	if node.Record.CLIVersion == "" && s.ready.CLI.Version != nil {
		node.Record.CLIVersion = *s.ready.CLI.Version
	}
	if node.Record.Platform == "" && s.service != nil {
		local := s.service.Nodes()
		if len(local) > 0 && local[0].Record.NodeID == core.LocalNodeID {
			node.Record.OS = local[0].Record.OS
			node.Record.Arch = local[0].Record.Arch
			node.Record.Platform = local[0].Record.Platform
			if node.Record.Hostname == "" {
				node.Record.Hostname = local[0].Record.Hostname
			}
		}
	}
	node.Online = true
	return node
}

func (s *viewState) allManagedNodes() []core.NodeSnapshot {
	raw := s.nodes.snapshots
	if len(raw) == 0 {
		raw = []core.NodeSnapshot{s.activeNode()}
	}
	out := make([]core.NodeSnapshot, len(raw))
	for i, node := range raw {
		out[i] = s.effectiveNodeSnapshot(node)
	}
	return out
}

func (s *viewState) findManagedNode(nodeID string) (core.NodeSnapshot, bool) {
	for _, node := range s.allManagedNodes() {
		if node.Record.NodeID == nodeID {
			return node, true
		}
	}
	return core.NodeSnapshot{}, false
}

func (s *viewState) localizedNodeName(c *ui.Context, node core.NodeSnapshot) string {
	name := strings.TrimSpace(node.Record.DisplayName)
	if node.Record.NodeID == core.LocalNodeID && (name == "" || name == core.LocalNodeID) {
		if host := strings.TrimSpace(node.Record.Hostname); host != "" {
			return host
		}
		return tr(c, "nodes.manage.role.local")
	}
	return nodeDisplayName(node)
}

func (s *viewState) localizedNodePlatformLabel(c *ui.Context, node core.NodeSnapshot) string {
	node = s.effectiveNodeSnapshot(node)
	if label := nodePlatformLabel(node); label != "" {
		return label
	}
	if snapshot, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); snapshot != nil && err == nil {
		hw := extractNodeHardware(snapshot)
		if hwRaw, mErr := json.Marshal(hw); mErr == nil {
			if summary := core.FormatNodeHardwareSummary("", hwRaw); summary != "" {
				return summary
			}
		}
		return s.hardwareCompactSummary(c, snapshot, nil)
	}
	return ""
}

func (s *viewState) nodeIsChecking(nodeID string) bool {
	if nodeID == core.LocalNodeID {
		return s.device.Refreshing || s.actionBusy("refresh-device")
	}
	return s.nodes.checkAllBusy || (s.nodes.checking != nil && s.nodes.checking[nodeID])
}

func (s *viewState) tunnelsForNode(nodeID string) []remote.TunnelInfo {
	var out []remote.TunnelInfo
	for _, tunnel := range s.nodes.tunnels {
		if tunnel.NodeID == nodeID {
			out = append(out, tunnel)
		}
	}
	return out
}

func (s *viewState) cachedReportCountForNode(nodeID string) int {
	count := 0
	for _, report := range s.reportSummaries() {
		if report.IsRemote && (nodeID == "" || report.NodeID == nodeID) {
			count++
		}
	}
	return count
}

func (s *viewState) nodeTransportBadge(c *ui.Context, node core.NodeSnapshot) string {
	if node.Record.NodeID == core.LocalNodeID || node.Record.Transport == core.NodeTransportLocal {
		return tr(c, "nodes.manage.role.local")
	}
	if node.Record.Transport == core.NodeTransportSSH {
		return tr(c, "nodes.manage.transport.ssh")
	}
	if meta, ok := s.nodes.probeMeta[node.Record.NodeID]; ok {
		switch meta.NetworkHint {
		case "LAN":
			return tr(c, "nodes.manage.transport.lan")
		case "Tailscale":
			return tr(c, "nodes.manage.transport.tailscale")
		}
	}
	return tr(c, "nodes.manage.transport.mtls")
}

func (s *viewState) nodeStatusBadge(c *ui.Context, node core.NodeSnapshot) (string, stateKind) {
	if s.nodeIsChecking(node.Record.NodeID) {
		return tr(c, "nodes.manage.status.checking"), stateActive
	}
	if !node.Online {
		return tr(c, "nodes.remote.offline"), stateNeutral
	}
	if meta, ok := s.nodes.probeMeta[node.Record.NodeID]; ok && meta.LatencyMS != nil && *meta.LatencyMS > 0 {
		return trf(c, "nodes.manage.status.online_latency", "ms", *meta.LatencyMS), stateSuccess
	}
	return tr(c, "nodes.remote.online"), stateSuccess
}

func (s *viewState) nodeCLIOutdated(node core.NodeSnapshot) bool {
	if node.Record.NodeID == core.LocalNodeID {
		return s.ready.CLI.Status == "outdated"
	}
	ver := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v")
	hubVer := strings.TrimPrefix(strings.TrimSpace(core.Version), "v")
	return ver != "" && hubVer != "" && hubVer != "dev" && ver != hubVer
}

func (s *viewState) currentClockTime() time.Time {
	if s.preview != nil {
		if clock, ok := s.preview.(previewClockMode); ok {
			return clock.now()
		}
	}
	return time.Now()
}

func (s *viewState) formatRelativeNodeTime(c *ui.Context, ts time.Time) string {
	if ts.IsZero() {
		return tr(c, "nodes.manage.last_seen_unknown")
	}
	diff := s.currentClockTime().Sub(ts)
	switch {
	case diff < time.Minute:
		return tr(c, "nodes.manage.time.just_now")
	case diff < time.Hour:
		return trf(c, "nodes.manage.time.minutes_ago", "count", max(1, int(diff.Minutes())))
	case diff < 24*time.Hour:
		return trf(c, "nodes.manage.time.hours_ago", "count", max(1, int(diff.Hours())))
	default:
		return trf(c, "nodes.manage.time.days_ago", "count", max(1, int(diff.Hours()/24)))
	}
}

func (s *viewState) nodeSpecLine(c *ui.Context, node core.NodeSnapshot) string {
	var parts []string
	if hw := s.localizedNodePlatformLabel(c, node); hw != "" {
		parts = append(parts, hw)
	}
	if platform := nodeTargetPlatform(node); platform != "" && !strings.Contains(strings.Join(parts, " "), platform) {
		parts = append(parts, platform)
	}
	if ver := strings.TrimPrefix(strings.TrimSpace(node.Record.CLIVersion), "v"); ver != "" && !s.nodeCLIOutdated(node) {
		parts = append(parts, trf(c, "nodes.manage.cli_version", "version", ver))
	}
	return strings.Join(parts, " · ")
}

func (s *viewState) nodeActivityLine(c *ui.Context, node core.NodeSnapshot) (string, stateKind) {
	if !node.Online {
		if meta, ok := s.nodes.probeMeta[node.Record.NodeID]; ok && meta.LastError != nil && meta.LastError.Message != "" {
			return meta.LastError.Message, stateWarning
		}
		if node.Record.LastSeenAt != nil && !node.Record.LastSeenAt.IsZero() {
			return trf(c, "nodes.manage.last_seen", "time", s.formatRelativeNodeTime(c, *node.Record.LastSeenAt)), stateNeutral
		}
		return tr(c, "nodes.manage.last_seen_unknown"), stateNeutral
	}
	runningSvc := 0
	for _, svc := range node.Services {
		if svc.State == "running" || svc.State == "starting" {
			runningSvc++
		}
	}
	activeJobs := 0
	if node.Record.NodeID == core.LocalNodeID {
		q := s.queueActivity()
		activeJobs = q.running + q.waiting
	} else {
		for _, job := range node.Jobs {
			if !terminal(job.Task.State) {
				activeJobs++
			}
		}
	}
	tunnels := len(s.tunnelsForNode(node.Record.NodeID))
	var parts []string
	if runningSvc > 0 {
		parts = append(parts, trf(c, "nodes.manage.activity.services", "count", runningSvc))
	}
	if activeJobs > 0 {
		parts = append(parts, trf(c, "nodes.manage.activity.jobs", "count", activeJobs))
	}
	if tunnels > 0 {
		parts = append(parts, trf(c, "nodes.manage.activity.tunnels", "count", tunnels))
	}
	if len(parts) == 0 {
		parts = append(parts, tr(c, "nodes.manage.activity.idle"))
	}
	if meta, ok := s.nodes.probeMeta[node.Record.NodeID]; ok && !meta.CheckedAt.IsZero() && s.currentClockTime().Sub(meta.CheckedAt) < time.Minute {
		parts = append(parts, tr(c, "nodes.manage.checked_just_now"))
	}
	return strings.Join(parts, " · "), stateNeutral
}

func (s *viewState) setNodeChecking(nodeID string, active bool) {
	if s.nodes.checking == nil {
		s.nodes.checking = map[string]bool{}
	}
	if active {
		s.nodes.checking[nodeID] = true
	} else {
		delete(s.nodes.checking, nodeID)
	}
}

func (s *viewState) recordNodeProbe(nodeID string, meta nodeProbeMeta) {
	if s.nodes.probeMeta == nil {
		s.nodes.probeMeta = map[string]nodeProbeMeta{}
	}
	prev := s.nodes.probeMeta[nodeID]
	if meta.NetworkHint == "" {
		meta.NetworkHint = prev.NetworkHint
	}
	if meta.SourceAddr == "" {
		meta.SourceAddr = prev.SourceAddr
	}
	if meta.Autostart == nil {
		meta.Autostart = prev.Autostart
	}
	s.nodes.probeMeta[nodeID] = meta
}

func (s *viewState) checkNodeStatus(nodeID string) {
	if nodeID == "" || s.nodeIsChecking(nodeID) {
		return
	}
	if nodeID == core.LocalNodeID {
		s.refreshDevice()
		return
	}
	if s.nodes.checkNodeFn != nil {
		s.setNodeChecking(nodeID, true)
		fn := s.nodes.checkNodeFn
		if s.preview != nil {
			_, _ = fn(s.nodeContext(), nodeID)
			return
		}
		go func() {
			start := time.Now()
			meta, err := fn(s.nodeContext(), nodeID)
			elapsed := max(1, int(time.Since(start).Milliseconds()))
			s.updateView(func() {
				s.setNodeChecking(nodeID, false)
				meta.CheckedAt = time.Now()
				meta.LastError = err
				if err == nil && meta.LatencyMS == nil {
					meta.LatencyMS = &elapsed
				}
				s.recordNodeProbe(nodeID, meta)
				s.syncNodeState()
				node, _ := s.findManagedNode(nodeID)
				s.emitNodeProbeToast(node, meta, err)
			})
		}()
		return
	}
	if s.service == nil {
		return
	}
	s.setNodeChecking(nodeID, true)
	go func() {
		start := time.Now()
		_, err := s.service.RefreshNodeDevice(s.nodeContext(), nodeID)
		elapsed := max(1, int(time.Since(start).Milliseconds()))
		s.updateView(func() {
			s.setNodeChecking(nodeID, false)
			s.syncNodeState()
			snap, _ := s.findManagedNode(nodeID)
			meta := nodeProbeMeta{CheckedAt: time.Now()}
			if err != nil {
				meta.LastError = err
			} else if !snap.Online {
				err = core.Err("node_offline")
				meta.LastError = err
			} else {
				meta.LatencyMS = &elapsed
			}
			s.recordNodeProbe(nodeID, meta)
			s.emitNodeProbeToast(snap, meta, err)
		})
	}()
}

func (s *viewState) emitNodeProbeToast(node core.NodeSnapshot, meta nodeProbeMeta, err *core.ApiError) {
	name := nodeDisplayName(node)
	if err != nil || !node.Online {
		s.enqueueStatusToast(l10n.TRf("nodes.manage.toast.offline", "node", name))
		return
	}
	if meta.LatencyMS != nil && *meta.LatencyMS > 0 {
		s.enqueueStatusToast(l10n.TRf("nodes.manage.toast.online_latency", "node", name, "ms", *meta.LatencyMS))
		return
	}
	s.enqueueStatusToast(l10n.TRf("nodes.manage.toast.online", "node", name))
}

func (s *viewState) checkAllNodesStatus() {
	if s.nodes.checkAllBusy {
		return
	}
	if s.preview != nil && s.nodes.checkNodeFn != nil {
		s.nodes.checkAllBusy = true
		for _, node := range s.allManagedNodes() {
			if node.Record.NodeID != core.LocalNodeID {
				_, _ = s.nodes.checkNodeFn(context.Background(), node.Record.NodeID)
			}
		}
		return
	}
	s.nodes.checkAllBusy = true
	remoteIDs := make([]string, 0)
	for _, n := range s.allManagedNodes() {
		if n.Record.NodeID != core.LocalNodeID {
			remoteIDs = append(remoteIDs, n.Record.NodeID)
		}
	}
	go func() {
		latencies := map[string]int{}
		errs := map[string]*core.ApiError{}
		if s.service != nil {
			_ = s.service.RefreshDevice()
			for _, id := range remoteIDs {
				t0 := time.Now()
				_, err := s.service.RefreshNodeDevice(s.nodeContext(), id)
				if err != nil {
					errs[id] = err
				} else {
					latencies[id] = max(1, int(time.Since(t0).Milliseconds()))
				}
			}
		}
		s.updateView(func() {
			s.nodes.checkAllBusy = false
			s.syncNodeState()
			nodes := s.allManagedNodes()
			online := 0
			now := time.Now()
			for _, n := range nodes {
				id := n.Record.NodeID
				if n.Online && errs[id] == nil {
					online++
					meta := nodeProbeMeta{CheckedAt: now}
					if ms, ok := latencies[id]; ok {
						meta.LatencyMS = &ms
					}
					s.recordNodeProbe(id, meta)
				} else {
					probeErr := errs[id]
					if probeErr == nil {
						probeErr = core.Err("node_offline")
					}
					s.recordNodeProbe(id, nodeProbeMeta{CheckedAt: now, LastError: probeErr})
				}
			}
			s.enqueueStatusToast(l10n.TRf("nodes.manage.checked_all", "online", online, "total", len(nodes)))
		})
	}()
}
