//go:build ui_debug && !release

package pages

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

const previewROCmNodeID = "node-linux-rocm"

const previewSnapshotWin4090 = `{
	"hardware": {
		"platform": "Windows",
		"os_version": "11",
		"cpu_model": "AMD Ryzen 9 7950X",
		"logical_cpus": 32,
		"architecture": "amd64",
		"cpu_features": { "avx2": true, "avx512f": true },
		"memory_total_bytes": 68719476736,
		"memory_available_bytes": 41875931136,
		"disk_free_bytes": 442918502400,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [
				{
					"name": "NVIDIA GeForce RTX 4090",
					"vendor": "nvidia",
					"arch_family": "Ada Lovelace",
					"driver_version": "572.16",
					"memory_total_bytes": 25769803776
				}
			]
		}
	}
}`

const previewSnapshotLinuxH100 = `{
	"hardware": {
		"platform": "Linux",
		"os_version": "Ubuntu 24.04",
		"cpu_model": "AMD EPYC 9354 32-Core Processor",
		"logical_cpus": 64,
		"architecture": "amd64",
		"cpu_features": { "avx2": true, "avx512f": true },
		"memory_total_bytes": 549755813888,
		"memory_available_bytes": 498216206336,
		"disk_free_bytes": 1979120929996,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [
				{
					"name": "NVIDIA H100 PCIe",
					"vendor": "nvidia",
					"arch_family": "Hopper",
					"driver_version": "565.57.01",
					"memory_total_bytes": 85899345920
				},
				{
					"name": "NVIDIA H100 PCIe",
					"vendor": "nvidia",
					"arch_family": "Hopper",
					"driver_version": "565.57.01",
					"memory_total_bytes": 85899345920
				}
			]
		}
	}
}`

const previewSnapshotLinuxROCm = `{
	"hardware": {
		"platform": "Linux",
		"os_version": "Ubuntu 24.04",
		"cpu_model": "AMD Ryzen 7 7800X3D",
		"logical_cpus": 16,
		"architecture": "amd64",
		"cpu_features": { "avx2": true, "avx512f": true },
		"memory_total_bytes": 68719476736,
		"memory_available_bytes": 52613349376,
		"disk_free_bytes": 312459264000,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [
				{
					"name": "AMD Radeon RX 7900 XTX",
					"vendor": "amd",
					"arch_family": "RDNA 3",
					"driver_version": "ROCm 6.3",
					"memory_total_bytes": 25769803776
				}
			]
		}
	}
}`

func seedPreviewNodeManageHooks(s *viewState) {
	now := s.currentClockTime()
	autoTrue, autoFalse := true, false
	latWin, latROCm := 6, 24
	if s.nodes.probeMeta == nil {
		s.nodes.probeMeta = map[string]nodeProbeMeta{}
	}
	s.nodes.probeMeta[previewWinNodeID] = nodeProbeMeta{
		LatencyMS:   &latWin,
		Autostart:   &autoTrue,
		NetworkHint: "LAN",
		SourceAddr:  "192.168.1.42:48860",
	}
	s.nodes.probeMeta[previewCloudNodeID] = nodeProbeMeta{
		Autostart:   &autoTrue,
		NetworkHint: "Tailscale",
		SourceAddr:  "100.84.1.18:48860",
	}
	s.nodes.probeMeta[previewROCmNodeID] = nodeProbeMeta{
		LatencyMS:  &latROCm,
		Autostart:  &autoFalse,
		SourceAddr: "ssh ubuntu@10.0.4.12",
	}

	s.nodes.renameNodeFn = func(nodeID, next string) *core.ApiError {
		for i := range s.nodes.snapshots {
			if s.nodes.snapshots[i].Record.NodeID == nodeID {
				s.nodes.snapshots[i].Record.DisplayName = next
			}
		}
		for i := range s.nodes.tunnels {
			if s.nodes.tunnels[i].NodeID == nodeID {
				s.nodes.tunnels[i].NodeName = next
			}
		}
		for i := range s.nodes.unifiedReports {
			if s.nodes.unifiedReports[i].NodeID == nodeID {
				s.nodes.unifiedReports[i].NodeName = next
			}
		}
		return nil
	}

	s.nodes.removeNodeFn = func(nodeID string, _ bool) *core.ApiError {
		if p, ok := s.preview.(*previewSession); ok && p.takeFailure() {
			return core.Err("remote_rpc_failed")
		}
		s.removeNodeInMemory(nodeID)
		return nil
	}

	s.nodes.checkNodeFn = func(_ context.Context, nodeID string) (nodeProbeMeta, *core.ApiError) {
		p, hasPreview := s.preview.(*previewSession)
		if !hasPreview {
			lat := 8
			s.setNodeChecking(nodeID, false)
			meta := nodeProbeMeta{LatencyMS: &lat, CheckedAt: now}
			s.recordNodeProbe(nodeID, meta)
			return meta, nil
		}
		fail := p.takeFailure()
		p.after("node-probe-"+nodeID, 360*time.Millisecond, func() {
			s.setNodeChecking(nodeID, false)
			allDone := true
			for _, busy := range s.nodes.checking {
				if busy {
					allDone = false
					break
				}
			}
			wasBatch := s.nodes.checkAllBusy
			if allDone {
				s.nodes.checkAllBusy = false
			}
			ts := s.currentClockTime()
			captured := ts.UTC().Format("2006-01-02 15:04 UTC")
			for i := range s.nodes.snapshots {
				snap := &s.nodes.snapshots[i]
				if snap.Record.NodeID != nodeID {
					continue
				}
				if fail {
					snap.Online = false
					err := core.Err("node_offline")
					meta := nodeProbeMeta{CheckedAt: ts, LastError: err}
					s.recordNodeProbe(nodeID, meta)
					s.syncCachedRemoteReportStates()
					if !wasBatch {
						s.emitNodeProbeToast(*snap, meta, err)
					}
				} else {
					snap.Online = true
					snap.Record.LastSeenAt = &ts
					snap.DeviceSnapshot.CapturedAt = &captured
					lat := previewLatencyForNode(nodeID)
					meta := nodeProbeMeta{LatencyMS: &lat, CheckedAt: ts}
					s.recordNodeProbe(nodeID, meta)
					s.syncCachedRemoteReportStates()
					if !wasBatch {
						s.emitNodeProbeToast(*snap, meta, nil)
					}
				}
			}
			if wasBatch && allDone {
				nodes := s.allManagedNodes()
				online := 0
				for _, n := range nodes {
					if n.Online {
						online++
					}
				}
				s.enqueueStatusToast(l10n.TRf("nodes.manage.checked_all", "online", online, "total", len(nodes)))
			}
		})
		return nodeProbeMeta{}, nil
	}
}

func previewLatencyForNode(nodeID string) int {
	switch nodeID {
	case previewWinNodeID:
		return 6
	case previewCloudNodeID:
		return 18
	case previewROCmNodeID:
		return 24
	default:
		return 10
	}
}

func seedPreviewNodeManageFleet(s *viewState) {
	seedPreviewNodes(s)
	pairedROCm := time.Date(2026, 11, 20, 14, 30, 0, 0, time.UTC)
	seenROCm := s.currentClockTime().Add(-2 * time.Minute)
	capturedROCm := "2026-11-29 01:55 UTC"
	rocmNode := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID:          previewROCmNodeID,
			DisplayName:     "DevBox-ROCm",
			Hostname:        "rocm-workstation",
			OS:              "linux",
			Arch:            "amd64",
			Platform:        "linux/amd64",
			CLIVersion:      "0.0.19",
			HardwareSummary: "Ubuntu 24.04 · RX 7900 XTX 24GB",
			Transport:       core.NodeTransportSSH,
			SSHCommandSafe:  "ssh ubuntu@10.0.4.12",
			PairedAt:        pairedROCm,
			LastSeenAt:      &seenROCm,
		},
		Online: true,
		DeviceSnapshot: core.DeviceResponse{
			Snapshot:   json.RawMessage(previewSnapshotLinuxROCm),
			CapturedAt: &capturedROCm,
		},
	}
	s.nodes.snapshots = append(s.nodes.snapshots, rocmNode)
	s.nodes.tunnels = []remote.TunnelInfo{
		{
			TunnelID: "tunnel-win", NodeID: previewWinNodeID, NodeName: "Win-RTX4090",
			ServiceID: "qwen-win", ModelName: "Qwen3-32B-Q4_K_M",
			LocalPort: 18001, LocalURL: "http://127.0.0.1:18001/v1", RemotePort: 48857,
		},
	}
	localRep := core.UnifiedReportSummary{
		ReportSummary: previewReportSummary("preview-report"), ReportRef: "preview-report",
		NodeID: core.LocalNodeID, NodeName: "Mac M3 Max", SourceOnline: true,
	}
	winRep := core.UnifiedReportSummary{
		ReportSummary: previewReportSummary("compare-report"), ReportRef: previewRemoteRef,
		NodeID: previewWinNodeID, NodeName: "Win-RTX4090", IsRemote: true, SourceOnline: true, VerifiedFromRaw: true,
	}
	h100Rep := core.UnifiedReportSummary{
		ReportSummary: previewReportSummary("h100-report"), ReportRef: "remote://node-linux-h100/h100-report",
		NodeID: previewCloudNodeID, NodeName: "Lab-H100", IsRemote: true, SourceOnline: false, VerifiedFromRaw: true,
	}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{localRep, winRep, h100Rep}
	s.nodes.reportsLoaded = true
	s.selected = "settings"
	s.settingsTab = settingsTabNodes
}

func previewNodeManageScene(s *viewState) {
	seedPreviewNodeManageFleet(s)
	s.nodes.activeID = previewWinNodeID
	if os.Getenv("INFERYARD_DEBUG_REMOVE_DIALOG") == "1" {
		s.requestRemoveNode(previewWinNodeID)
	}
}

func previewNodeConfigDrawerScene(s *viewState) {
	seedPreviewNodeManageFleet(s)
	s.nodes.activeID = core.LocalNodeID
	s.openNodeConfig(previewCloudNodeID)
}
