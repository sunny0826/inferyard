package pages

import (
	"context"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func (s *viewState) syncNodeState() {
	if s.service == nil || s.preview != nil {
		return
	}
	s.nodes.snapshots = s.service.Nodes()
	s.syncCachedRemoteReportStates()
	s.syncRemoteSpeedHistory()
	s.syncRemoteRecentServicesCache()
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

func (s *viewState) syncRemoteRecentServicesCache() {
	if s.service == nil || s.preview != nil {
		return
	}
	cache := make(map[string][]core.ServicePreset, len(s.nodes.snapshots))
	for _, snap := range s.nodes.snapshots {
		id := snap.Record.NodeID
		if id == "" || id == core.LocalNodeID {
			continue
		}
		cache[id] = s.service.RecentNodeServices(id)
	}
	s.nodes.recentServices = cache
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
		case "node.download.updated":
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
	s.resetTargetTransientSelections()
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

func (s *viewState) currentTime() time.Time {
	if clock, ok := s.preview.(previewClockMode); ok {
		return clock.now()
	}
	return time.Now()
}

const nodeReconnectCommand = "inferyard agent run"

func (s *viewState) nodeCopyTime(command string) time.Time {
	if command == nodeReconnectCommand {
		return s.currentTime()
	}
	return time.Now()
}

func (s *viewState) saveNodeName(nodeID string) {
	name := strings.TrimSpace(s.nodes.configNameDraft)
	if name == "" || s.busy {
		return
	}
	rename := s.nodes.renameNodeFn
	if rename == nil && s.service != nil {
		rename = s.service.RenameNode
	}
	if rename == nil {
		return
	}
	s.performRemoteAction("rename-node", func() (string, *core.ApiError) {
		record, err := rename(nodeID, name)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			s.syncNodeState()
			s.refreshUnifiedReports()
			for i := range s.nodes.snapshots {
				if s.nodes.snapshots[i].Record.NodeID == nodeID {
					s.nodes.snapshots[i].Record.DisplayName = record.DisplayName
				}
			}
			for i := range s.nodes.tunnels {
				if s.nodes.tunnels[i].NodeID == nodeID {
					s.nodes.tunnels[i].NodeName = record.DisplayName
				}
			}
			for i := range s.nodes.unifiedReports {
				if s.nodes.unifiedReports[i].NodeID == nodeID {
					s.nodes.unifiedReports[i].NodeName = record.DisplayName
				}
			}
			if s.nodes.configNodeID == nodeID {
				s.nodes.configNameDraft = record.DisplayName
			}
		})
		return l10n.TRf("nodes.toast.renamed", "name", record.DisplayName), nil
	})
}

func (s *viewState) checkNode(nodeID string) {
	s.probeNodes(nodeID, false)
}

func (s *viewState) checkAllNodes() {
	s.probeNodes("", false)
}

func (s *viewState) probeNodes(nodeID string, rescan bool) {
	if s.busy || s.nodes.checkAllBusy || (nodeID == "" && len(s.nodes.checking) != 0) || s.nodeChecking(nodeID) {
		return
	}
	probe, probeAll := s.nodes.probeNodeFn, s.nodes.probeAllNodesFn
	refreshAssets := s.nodes.refreshNodeAssetsFn
	if s.service != nil {
		if probe == nil {
			probe = s.service.ProbeNode
		}
		if probeAll == nil {
			probeAll = s.service.ProbeAllNodes
		}
	}
	if (nodeID == "" && probeAll == nil) || (nodeID != "" && probe == nil) {
		return
	}
	if nodeID == "" {
		s.nodes.checkAllBusy = true
	} else {
		if s.nodes.checking == nil {
			s.nodes.checking = make(map[string]bool)
		}
		s.nodes.checking[nodeID] = true
	}
	node, _ := s.findNode(nodeID)
	run := func() (string, *core.ApiError) {
		defer s.updateView(func() {
			s.nodes.checkAllBusy = false
			delete(s.nodes.checking, nodeID)
			s.syncNodeState()
			s.syncCachedRemoteReportStates()
		})
		if nodeID == "" {
			results, err := probeAll(s.nodeContext())
			if err != nil {
				return "", err
			}
			online, localChecked := 0, false
			for _, result := range results {
				localChecked = localChecked || result.NodeID == core.LocalNodeID
				if result.Online {
					online++
				}
			}
			total := len(results)
			if !localChecked {
				total++
				if probe != nil {
					_, _ = probe(s.nodeContext(), core.LocalNodeID)
				}
				online++
			}
			return l10n.TRf("nodes.popover.checked_all", "online", online, "total", total), nil
		}
		result, err := probe(s.nodeContext(), nodeID)
		if err != nil {
			return "", err
		}
		name := nodeDisplayName(node)
		if !result.Online {
			return l10n.TRf("nodes.toast.offline", "node", name), nil
		}
		if rescan {
			if refreshAssets != nil {
				if _, err := refreshAssets(s.nodeContext(), nodeID); err != nil {
					return "", err
				}
			} else if s.service != nil {
				if refreshed, nodeErr := s.service.Node(nodeID); nodeErr == nil && refreshed.AssetsSnapshot.AssetsError != nil {
					return "", refreshed.AssetsSnapshot.AssetsError
				}
			}
			return l10n.TRf("nodes.lib.toast.rescanned", "node", name), nil
		}
		if result.LatencyMS != nil {
			return l10n.TRf("nodes.toast.online_ms", "node", name, "ms", *result.LatencyMS), nil
		}
		return l10n.TRf("nodes.toast.online", "node", name), nil
	}
	if s.nodes.scheduleNodeProbeFn != nil {
		originPage := s.selected
		s.nodes.scheduleNodeProbeFn(func() {
			message, err := run()
			if err != nil {
				s.failure, s.failurePage = err, originPage
			} else {
				s.enqueueStatusToast(message)
			}
		})
		return
	}
	s.performRemoteAction("probe-nodes", run)
}

func (s *viewState) confirmRemoveNode(nodeID string, cleanCache bool) {
	node, ok := s.findNode(nodeID)
	if !ok || nodeID == core.LocalNodeID || s.busy {
		return
	}
	remove := s.nodes.removeNodeFn
	if remove == nil && s.service != nil {
		remove = s.service.RemoveNodeWithOptions
	}
	if remove == nil {
		return
	}
	opts := core.NodeRemoveOptions{CleanCachedReports: cleanCache}
	s.performRemoteAction("remove-node", func() (string, *core.ApiError) {
		if err := remove(nodeID, opts); err != nil {
			return "", err
		}
		s.updateView(func() {
			s.nodes.removeOpen = false
			s.nodes.removeTargetID = ""
			if s.nodes.configNodeID == nodeID {
				s.nodes.configOpen = false
				s.nodes.configNodeID = ""
			}
			delete(s.nodes.downloadRequests, nodeID)
			delete(s.nodes.remoteStarterSelected, nodeID)
			if s.nodes.activeID == nodeID {
				s.selectViewNode(core.LocalNodeID)
			}
			s.syncNodeState()
			s.refreshUnifiedReports()
		})
		return l10n.TRf("nodes.toast.removed", "node", nodeDisplayName(node)), nil
	})
}
