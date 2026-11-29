package pages

import (
	"context"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func (s *viewState) syncNodeState() {
	if s.service == nil || s.preview != nil {
		return
	}
	s.nodes.snapshots = s.service.Nodes()
	s.syncCachedRemoteReportStates()
	s.nodes.activeID = s.service.ActiveViewNodeID()
	s.nodes.tunnels = s.service.Tunnels()
	s.nodes.pairingRequests = s.service.PendingPairingRequests()
	if session, ok := s.service.ActiveNodePairing(); ok {
		s.nodes.pairing = &session
	} else {
		s.nodes.pairing = nil
	}
	node := s.activeNode()
	if node.Record.NodeID != core.LocalNodeID && s.nodes.catalogNodeID != node.Record.NodeID {
		catalog, err := s.service.EngineCatalogForNode(node.Record.NodeID)
		if err == nil {
			s.nodes.catalog = catalog
			s.nodes.catalogNodeID = node.Record.NodeID
		}
	}
}

func (s *viewState) ingestNodeEvents(events []core.Event) {
	if s.service == nil || s.preview != nil {
		return
	}
	sync, syncReports := false, false
	for _, event := range events {
		switch event.Type {
		case "node.pairing_requested":
			s.nodes.addOpen = true
			sync = true
		case "remote_report.imported":
			sync, syncReports = true, true
		default:
			if strings.HasPrefix(event.Type, "node.") {
				sync, syncReports = true, true
			}
		}
	}
	if sync {
		s.syncNodeState()
	}
	if syncReports {
		s.refreshUnifiedReports()
	}
}

func (s *viewState) refreshUnifiedReports() {
	if s.service == nil || s.preview != nil {
		return
	}
	reports, err := s.service.AllReports()
	if err == nil {
		s.nodes.unifiedReports = reports
		s.nodes.reportsLoaded = true
	}
}

func (s *viewState) selectViewNode(nodeID string) {
	if nodeID == "" || nodeID == s.nodes.activeID {
		return
	}
	setActive := s.nodes.setActiveNodeFn
	if setActive == nil && s.service != nil {
		setActive = s.service.SetActiveViewNodeID
	}
	if setActive == nil {
		return
	}
	if err := setActive(nodeID); err != nil {
		s.failure, s.failurePage = err, s.selected
		return
	}
	s.nodes.activeID = nodeID
	s.nodes.catalogNodeID = ""
	s.nodes.serviceFormOpen = false
	s.nodes.serviceModel, s.nodes.serviceEngine, s.nodes.serviceContext, s.nodes.servicePort = "", "", "", ""
	s.nodes.benchmarkFormOpen = false
	s.nodes.benchmarkConfigs = ""
	s.closeOpenedReport()
	s.nodes.compareOpen = false
	if s.preview == nil {
		s.syncNodeState()
	}
}

func (s *viewState) nodeDownloadOptions() (string, string) {
	if s.service == nil {
		return "", ""
	}
	effective := s.service.Settings().Effective
	return effective.DownloadSource, emptyText(effective.DownloadProxy)
}

func (s *viewState) openAddNodeDialog() {
	s.nodes.addOpen = true
	s.nodes.pairingErr = nil
	if s.preview != nil {
		if s.nodes.pairing == nil && s.nodes.startPairingFn != nil {
			s.refreshNodePairing()
		}
		return
	}
	if s.service == nil && s.nodes.startPairingFn == nil {
		return
	}
	if s.service != nil {
		if session, ok := s.service.ActiveNodePairing(); ok {
			s.nodes.pairing = &session
			return
		}
	}
	s.refreshNodePairing()
}

func (s *viewState) refreshNodePairing() {
	s.nodes.pairingErr = nil
	start := s.nodes.startPairingFn
	if start == nil && s.service != nil {
		start = s.service.StartNodePairing
	}
	if start == nil {
		return
	}
	source, proxy := s.nodeDownloadOptions()
	session, err := start(s.nodeContext(), remote.PairingSessionOptions{DownloadSource: source, DownloadProxy: proxy})
	if err != nil {
		s.nodes.pairingErr = err
		return
	}
	s.nodes.pairing = &session
	s.nodes.pairCandidateIdx = 0
}

func (s *viewState) submitPairingDecision(request remote.PairingRequest, option remote.PairingOption) {
	decide := s.nodes.decidePairingFn
	if decide == nil && s.service != nil {
		decide = s.service.DecideNodePairing
	}
	if decide == nil {
		return
	}
	displayName := request.Hostname
	if s.nodes.approveRequestID == request.RequestID {
		if custom := strings.TrimSpace(s.nodes.approveDisplayName); custom != "" {
			displayName = custom
		}
	}
	record, err := decide(remote.PairingDecision{RequestID: request.RequestID, Option: option, DisplayName: displayName})
	if option == remote.PairingReject {
		s.nodes.pairingRequests = nil
		s.nodes.approveRequestID, s.nodes.approveDisplayName = "", ""
		s.nodes.addOpen = false
		return
	}
	if err != nil {
		s.nodes.pairingErr = err
		return
	}
	s.nodes.pairingRequests = nil
	s.nodes.approveRequestID, s.nodes.approveDisplayName = "", ""
	s.nodes.addOpen = false
	s.selectViewNode(record.NodeID)
}

func (s *viewState) openServiceTunnel(node core.NodeSnapshot, service core.EngineState) {
	if service.Port < 1 {
		return
	}
	req := remote.OpenTunnelRequest{
		NodeID: node.Record.NodeID, NodeName: node.Record.DisplayName,
		ServiceID: service.ServiceID, ModelName: s.serviceModelTitle(nil, service),
		EngineName: serviceEngineTitle(service), RemotePort: service.Port,
	}
	open := s.nodes.openTunnelFn
	if open == nil && s.service != nil {
		open = s.service.OpenNodeTunnel
	}
	if open == nil {
		return
	}
	if _, err := open(s.ctx, req); err != nil {
		s.failure, s.failurePage = err, s.selected
		return
	}
	if s.preview == nil {
		s.syncNodeState()
	}
}

func (s *viewState) closeTunnel(tunnelID string) {
	closeFn := s.nodes.closeTunnelFn
	if closeFn == nil && s.service != nil {
		closeFn = s.service.CloseNodeTunnel
	}
	if closeFn == nil {
		return
	}
	if err := closeFn(tunnelID); err != nil {
		s.failure, s.failurePage = err, s.selected
		return
	}
	if s.preview == nil {
		s.syncNodeState()
	}
}

func (s *viewState) nodeContext() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}
