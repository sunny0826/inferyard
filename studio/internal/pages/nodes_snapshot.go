package pages

import (
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

type nodeStateSnapshot struct {
	valid           bool
	hasNodeState    bool
	snapshots       []core.NodeSnapshot
	recentServices  map[string][]core.ServicePreset
	activeID        string
	tunnels         []remote.TunnelInfo
	pairingRequests []remote.PairingRequest
	pairing         *remote.PairingSession
	catalogNodeID   string
	catalog         []core.EngineFamilyCatalog
	hasCatalog      bool
	hasReports      bool
	unifiedReports  []core.UnifiedReportSummary
}

func nodeEventsPlan(events []core.Event) (syncNodes, syncReports, openAdd, clearRemoteExcl bool) {
	for _, event := range events {
		switch event.Type {
		case "node.pairing_requested":
			openAdd, syncNodes = true, true
		case "node.download.updated":
			syncNodes = true
		case "remote_report.imported":
			syncNodes, syncReports, clearRemoteExcl = true, true, true
		default:
			if strings.HasPrefix(event.Type, "node.") {
				syncNodes, syncReports = true, true
			}
		}
	}
	return syncNodes, syncReports, openAdd, clearRemoteExcl
}

func (s *viewState) captureNodeStateSnapshot(includeReports bool) nodeStateSnapshot {
	if s.service == nil || s.preview != nil {
		return nodeStateSnapshot{}
	}
	snapshots := s.service.Nodes()
	recent := make(map[string][]core.ServicePreset, len(snapshots))
	for _, snap := range snapshots {
		if id := snap.Record.NodeID; id != "" && id != core.LocalNodeID {
			recent[id] = s.service.RecentNodeServices(id)
		}
	}
	activeID := s.service.ActiveViewNodeID()
	out := nodeStateSnapshot{
		valid:           true,
		hasNodeState:    true,
		snapshots:       snapshots,
		recentServices:  recent,
		activeID:        activeID,
		tunnels:         s.service.Tunnels(),
		pairingRequests: s.service.PendingPairingRequests(),
	}
	if session, ok := s.service.ActiveNodePairing(); ok {
		out.pairing = &session
	}
	if activeID != "" && activeID != core.LocalNodeID {
		if catalog, err := s.service.EngineCatalogForNode(activeID); err == nil {
			out.catalogNodeID, out.catalog, out.hasCatalog = activeID, catalog, true
		}
	}
	if includeReports {
		if reports, err := s.service.AllReports(); err == nil {
			out.unifiedReports, out.hasReports = reports, true
		}
	}
	return out
}

func (s *viewState) captureUnifiedReportsSnapshot() nodeStateSnapshot {
	if s.service == nil || s.preview != nil {
		return nodeStateSnapshot{}
	}
	reports, err := s.service.AllReports()
	if err != nil {
		return nodeStateSnapshot{}
	}
	return nodeStateSnapshot{
		valid:          true,
		hasReports:     true,
		unifiedReports: reports,
	}
}

func (s *viewState) applyNodeStateSnapshot(snap nodeStateSnapshot) {
	if !snap.valid {
		return
	}
	if snap.hasNodeState {
		s.nodes.snapshots = snap.snapshots
		s.nodes.recentServices = snap.recentServices
		s.nodes.activeID = snap.activeID
		s.nodes.tunnels = snap.tunnels
		s.nodes.pairingRequests = snap.pairingRequests
		s.nodes.pairing = snap.pairing
		if snap.hasCatalog {
			s.nodes.catalog = snap.catalog
			s.nodes.catalogNodeID = snap.catalogNodeID
		}
	}
	if snap.hasReports {
		s.nodes.unifiedReports = snap.unifiedReports
		s.nodes.reportsLoaded = true
	}
	if snap.hasNodeState || snap.hasReports {
		s.syncCachedRemoteReportStates()
	}
	if snap.hasNodeState {
		s.syncRemoteSpeedHistory()
	}
}

func (s *viewState) syncNodeStateFromBG(includeReports bool) {
	snap := s.captureNodeStateSnapshot(includeReports)
	if s.ctx != nil && s.ctx.Err() != nil {
		return
	}
	s.updateView(func() { s.applyNodeStateSnapshot(snap) })
}
