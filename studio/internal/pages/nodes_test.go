package pages

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func TestSelectViewNodeKeepsOtherNodeState(t *testing.T) {
	localService := core.EngineState{ServiceID: "local-service", State: "running"}
	tunnel := remote.TunnelInfo{TunnelID: "tunnel-1", NodeID: "node-a", LocalURL: "http://127.0.0.1:18001/v1"}
	s := &viewState{managedServices: []core.EngineState{localService}}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID}, Online: true, Services: []core.EngineState{localService}},
		{Record: core.NodeRecord{NodeID: "node-a"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-b"}, Online: true},
	}
	s.nodes.activeID = core.LocalNodeID
	s.nodes.tunnels = []remote.TunnelInfo{tunnel}
	selected := ""
	s.nodes.setActiveNodeFn = func(nodeID string) *core.ApiError { selected = nodeID; return nil }
	s.nodes.serviceFormOpen = true
	s.nodes.serviceModel = "/node-a/model.gguf"
	s.nodes.benchmarkFormOpen = true
	s.nodes.benchmarkConfigs = "/node-a/config.toml"
	s.selectViewNode("node-a")
	s.nodes.benchmarkConfigs = "/node-a/config.toml"
	s.selectViewNode("node-b")
	if s.nodes.benchmarkConfigs != "" || s.nodes.serviceModel != "" || s.nodes.benchmarkFormOpen || s.nodes.serviceFormOpen {
		t.Fatalf("switching nodes leaked remote drafts: %+v", s.nodes)
	}
	if got := compareSideModel(false, "", "Qwen3"); got != compareMissing {
		t.Fatalf("missing side model filled with %q, want %q", got, compareMissing)
	}
	if got := compareSideModel(true, "", "Qwen3"); got != "Qwen3" {
		t.Fatalf("present side model = %q, want Qwen3", got)
	}
	if selected != "node-b" || s.nodes.activeID != "node-b" {
		t.Fatalf("unexpected active node: selected=%q active=%q", selected, s.nodes.activeID)
	}
	if len(s.managedServices) != 1 || s.managedServices[0].State != "running" || len(s.nodes.tunnels) != 1 {
		t.Fatalf("switching nodes mutated services or tunnels: %+v %+v", s.managedServices, s.nodes.tunnels)
	}
}

func TestPairingUsesExplicitOptionsAndCustomDisplayName(t *testing.T) {
	s := &viewState{}
	s.nodes.setActiveNodeFn = func(string) *core.ApiError { return nil }
	request := previewPairingRequestForTest()
	var pairing remote.PairingDecision
	s.nodes.decidePairingFn = func(decision remote.PairingDecision) (core.NodeRecord, *core.ApiError) {
		pairing = decision
		return core.NodeRecord{NodeID: "node-a"}, nil
	}
	s.nodes.addOpen = true
	s.nodes.approveRequestID = request.RequestID
	s.nodes.approveDisplayName = "Office-4090"
	s.submitPairingDecision(request, remote.PairingApprove)
	if pairing.RequestID != request.RequestID || pairing.Option != remote.PairingApprove || pairing.DisplayName != "Office-4090" {
		t.Fatalf("unexpected pairing decision: %+v", pairing)
	}
	s.nodes.addOpen = true
	s.submitPairingDecision(request, remote.PairingReject)
	if pairing.Option != remote.PairingReject || s.nodes.addOpen {
		t.Fatalf("unexpected rejection: %+v open=%v", pairing, s.nodes.addOpen)
	}
}

func previewPairingRequestForTest() remote.PairingRequest {
	return remote.PairingRequest{RequestID: "pair-1", Hostname: "Win-RTX4090", Options: []remote.PairingOption{remote.PairingApprove, remote.PairingReject}}
}

func TestTunnelActionsPreserveEndpointAndDialogOmitsSSH(t *testing.T) {
	s := readyState("services")
	node := core.NodeSnapshot{
		Record: core.NodeRecord{
			NodeID:          "node-a",
			DisplayName:     "Node A",
			HardwareSummary: `{"cpu_model":"AMD EPYC","memory_total_bytes":68719476736,"gpu":{"devices":[{"name":"NVIDIA RTX 4090","memory_total_mib":24564}]}}`,
		},
		Online: true,
	}
	node.Services = []core.EngineState{{ServiceID: "svc", ModelName: "Qwen", State: "running", Port: 48857}}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "local"}, Online: true},
		node,
	}
	if got := nodePlatformLabel(node); got != "NVIDIA RTX 4090 24GB · 64GB RAM" {
		t.Fatalf("raw JSON hardware summary was not formatted: got %q", got)
	}

	var opened remote.OpenTunnelRequest
	s.nodes.openTunnelFn = func(_ context.Context, req remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError) {
		opened = req
		return remote.TunnelInfo{TunnelID: "tunnel-1", NodeID: req.NodeID, ServiceID: req.ServiceID, LocalURL: "http://127.0.0.1:18001/v1"}, nil
	}
	s.openServiceTunnel(node, node.Services[0])
	if opened.NodeID != "node-a" || opened.ServiceID != "svc" || opened.RemotePort != 48857 {
		t.Fatalf("unexpected tunnel request: %+v", opened)
	}
	closed := ""
	s.nodes.closeTunnelFn = func(id string) *core.ApiError { closed = id; return nil }
	s.closeTunnel("tunnel-1")
	if closed != "tunnel-1" {
		t.Fatalf("closed tunnel %q", closed)
	}

	// Clicking sidebar quick-add button opens pure pairing dialog with zero SSH tabs and refreshes expired session.
	refreshed := 0
	s.nodes.startPairingFn = func(context.Context, remote.PairingSessionOptions) (remote.PairingSession, *core.ApiError) {
		refreshed++
		return remote.PairingSession{
			Code: "654321", FormattedCode: "654-321",
			CLICommand:  "inferyard join 654-321",
			ExpiresAt:   time.Now().Add(5 * time.Minute),
			UnixCommand: "curl -fsSL http://192.168.1.25:48860/654321 | sh",
		}, nil
	}
	tt := ui.NewTester(s.view, 1120, 800)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.dialog.title"))
	tt.Frame()
	if !s.nodes.addOpen || refreshed != 1 || !tt.HasText("inferyard join 654-321") {
		t.Fatalf("expected quick-add button to open zero-IP pairing dialog, open=%v refreshed=%d texts=%v", s.nodes.addOpen, refreshed, tt.Texts())
	}
	for _, item := range tt.AccessAll() {
		if item.Role == ui.RoleTab {
			t.Fatalf("expected zero tabs (SSH removed) in add-node dialog, found tab %q", item.Name)
		}
	}
	// Simulate expiry and click refresh button.
	s.nodes.pairing.ExpiresAt = time.Now().Add(-time.Second)
	tt.Frame()
	if !tt.HasText(l10n.TR("nodes.pairing.expired")) {
		t.Fatalf("expected expired status strip, texts=%v", tt.Texts())
	}
	click(t, tt, l10n.TR("nodes.pairing.refresh"))
	tt.Frame()
	if refreshed != 2 || !tt.HasText("inferyard join 654-321") {
		t.Fatalf("expected refresh button to mint new session, refreshed=%d", refreshed)
	}
}

func TestNodeErrorMessagesAreLocalized(t *testing.T) {
	for _, code := range []string{"node_offline", "node_platform_unknown", "remote_rpc_failed"} {
		if core.Err(code).Message == "" {
			t.Fatalf("missing localized error for %q", code)
		}
	}
}

func TestReportCompareErrorReopensPickerAndWorkspaceResetsRefs(t *testing.T) {
	s := readyState("reports")
	s.reports = []core.ReportSummary{{ReportId: "r-a"}, {ReportId: "r-b"}}
	s.nodes.compareOpen = true
	s.nodes.compareLeftRef, s.nodes.compareRightRef = "r-a", "r-b"
	s.nodes.compareErr = &core.ApiError{Code: "unreadable", Message: "unreadable report"}

	tt := ui.NewTester(s.view, 1120, 800)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.compare.action"))
	tt.Frame()
	if !s.nodes.comparePickerOpen {
		t.Fatal("expected compare picker to open from error state")
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, l10n.TR("nodes.compare.title")); !ok {
		t.Fatalf("compare picker dialog did not render on error state: %v", tt.Texts())
	}

	s.resetWorkspace()
	if s.nodes.compareLeftRef != "" || s.nodes.compareRightRef != "" || s.nodes.compareErr != nil || s.nodes.compareOpen {
		t.Fatalf("resetWorkspace left stale compare state: %+v", s.nodes)
	}
	if got := s.reportSummaries(); len(got) != 0 {
		t.Fatalf("resetWorkspace left stale fallback reports: %+v", got)
	}
	s.openReportComparePicker()
	if s.nodes.comparePickerOpen {
		t.Fatal("compare picker opened immediately after resetWorkspace before new reports loaded")
	}
	s.reports = []core.ReportSummary{{ReportId: "r-c"}, {ReportId: "r-d"}}
	s.openReportComparePicker()
	if s.nodes.compareLeftRef != "r-c" || s.nodes.compareRightRef != "r-d" {
		t.Fatalf("compare picker did not default to new workspace reports: left=%q right=%q", s.nodes.compareLeftRef, s.nodes.compareRightRef)
	}

	s.nodes.unifiedReports = []core.UnifiedReportSummary{
		{ReportSummary: core.ReportSummary{ReportId: "local-1"}, ReportRef: "local-1", NodeID: core.LocalNodeID},
		{ReportSummary: core.ReportSummary{ReportId: "remote-1"}, ReportRef: "remote://node-a/remote-1", NodeID: "node-a", IsRemote: true},
	}
	s.nodes.reportsLoaded = true
	s.clearCleanedWorkspaceState()
	if got := s.reportSummaries(); len(got) != 1 || !got[0].IsRemote {
		t.Fatalf("cleaning local artifacts did not drop local unified reports: %+v", got)
	}
	s.openReportComparePicker()
	if s.nodes.comparePickerOpen {
		t.Fatal("compare picker opened with fewer than two remaining reports after cleanup")
	}

	s.resetWorkspace()
	if s.nodes.reportsLoaded || len(s.nodes.unifiedReports) != 0 {
		t.Fatalf("resetWorkspace left stale unifiedReports: loaded=%v len=%d", s.nodes.reportsLoaded, len(s.nodes.unifiedReports))
	}
}

func TestRemoteServiceCardWithoutTunnelRendersSingleUsageButton(t *testing.T) {
	s := readyState("services")
	node := core.NodeSnapshot{
		Record:   core.NodeRecord{NodeID: "node-a", DisplayName: "Node A"},
		Online:   true,
		Services: []core.EngineState{{ServiceID: "svc-1", ModelName: "Qwen", State: "running", Port: 48857}},
	}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID}, Online: true},
		node,
	}
	s.nodes.activeID = "node-a"

	tt := ui.NewTester(s.view, 1120, 800)
	tt.Frame()
	usageLabel := l10n.TR("services.card.action.usage")
	count := 0
	for _, item := range tt.AccessAll() {
		if item.Role == ui.RoleButton && item.Name == usageLabel {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("usage button count = %d, want 1", count)
	}
}

func TestRealPairingApprovalRendersAllRemotePages(t *testing.T) {
	for _, startPage := range []string{"services", "library", "benchmarks", "reports", "settings"} {
		t.Run(startPage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := t.TempDir()
			hub, err := remote.NewHub(remote.HubConfig{
				DataDir:        filepath.Join(dir, "hub"),
				ListenAddr:     "127.0.0.1:0",
				HTTPJoinAddr:   "127.0.0.1:0",
				CandidateHosts: []string{"127.0.0.1"},
				CLIVersion:     "0.0.24",
			})
			if err != nil {
				t.Fatal(err)
			}
			svc, apiErr := core.New(ctx, core.Options{
				SettingsPath: filepath.Join(dir, "settings.json"),
				RemoteHub:    hub,
			})
			if apiErr != nil {
				t.Fatal(apiErr)
			}
			defer func() { _ = svc.Shutdown(context.Background()) }()

			s := &viewState{
				ctx:      ctx,
				service:  svc,
				selected: startPage,
				loaded:   true,
				denied:   map[string]bool{},
				speed:    &speedWorkspace{},
			}
			s.bootstrap()
			s.openAddNodeDialog()
			if s.nodes.pairing == nil {
				t.Fatal("missing pairing session")
			}

			conn, err := tls.Dial("tcp", hub.Addr(), &tls.Config{
				MinVersion:         tls.VersionTLS13,
				InsecureSkipVerify: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_, _ = io.WriteString(conn, remote.HandshakePairPrefix+"\n")
			hello, _ := json.Marshal(map[string]any{
				"code":             s.nodes.pairing.Code,
				"hostname":         "San3an-win",
				"os":               "windows",
				"arch":             "amd64",
				"platform":         "windows/amd64",
				"cli_version":      "0.0.24",
				"hardware_summary": `{"cpu_model":"12th Gen Intel(R) Core(TM) i9-12900HX","logical_cpus":24}`,
				"autostart_mode":   "windows",
				"device_snapshot":  map[string]any{"cpu_model": "12th Gen Intel"},
			})
			_, _ = conn.Write(append(hello, '\n'))

			deadline := time.Now().Add(3 * time.Second)
			for len(svc.PendingPairingRequests()) == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			s.syncNodeState()
			if len(s.nodes.pairingRequests) == 0 {
				t.Fatal("missing pending pairing request")
			}

			// Verify pre-approval peer disconnect emits node.pairing_resolved and clears stale confirmation card.
			if startPage == "services" {
				_, _, cursor := svc.Bus.Subscribe()
				_ = conn.Close()
				discDeadline := time.Now().Add(3 * time.Second)
				for len(s.nodes.pairingRequests) > 0 && time.Now().Before(discDeadline) {
					events, _, next := svc.Bus.After(cursor)
					cursor = next
					if len(events) > 0 {
						s.ingestNodeEvents(events)
					} else {
						time.Sleep(10 * time.Millisecond)
					}
				}
				if len(s.nodes.pairingRequests) != 0 {
					t.Fatalf("peer disconnect did not clear stale pairing confirmation card: %+v", s.nodes.pairingRequests)
				}
				// Re-dial to complete the approval flow.
				conn, err = tls.Dial("tcp", hub.Addr(), &tls.Config{
					MinVersion:         tls.VersionTLS13,
					InsecureSkipVerify: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_, _ = io.WriteString(conn, remote.HandshakePairPrefix+"\n")
				_, _ = conn.Write(append(hello, '\n'))
				reDeadline := time.Now().Add(3 * time.Second)
				for len(svc.PendingPairingRequests()) == 0 && time.Now().Before(reDeadline) {
					time.Sleep(10 * time.Millisecond)
				}
				s.syncNodeState()
			}

			tt := ui.NewTester(s.view, 1280, 900)
			tt.Frame()
			if !tt.HasText("12th Gen Intel(R) Core(TM) i9-12900HX") {
				t.Fatalf("expected formatted hardware summary on confirmation card, texts=%v", tt.Texts())
			}
			click(t, tt, l10n.TR("nodes.pairing.approve"))
			if s.nodes.addOpen || s.nodes.activeID == core.LocalNodeID {
				t.Fatalf("pairing approval did not close dialog and switch active node: open=%v active=%q", s.nodes.addOpen, s.nodes.activeID)
			}
			tt.Frame()
			tt.Frame()
			for _, page := range []string{"services", "library", "benchmarks", "reports", "settings"} {
				s.selected = page
				tt.Frame()
			}
		})
	}
}

func TestNodeManagementUsesSharedProductionOverlays(t *testing.T) {
	s := remoteFormTestState("library", true)
	remoteNode := s.nodes.snapshots[0]
	s.nodes.snapshots = append([]core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Desk Mac"}, Online: true,
	}}, remoteNode)
	s.nodes.tunnels = []remote.TunnelInfo{{NodeID: "node-a", TunnelID: "mapped-service"}}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{{NodeID: "node-a", IsRemote: true, NodeName: "Linux GPU"}}
	updates := make(chan func(), 2)
	s.updateWindow = func(update func()) { updates <- update }
	s.nodes.setActiveNodeFn = func(string) *core.ApiError { return nil }
	s.nodes.renameNodeFn = func(id, name string) (core.NodeRecord, *core.ApiError) {
		return core.NodeRecord{NodeID: id, DisplayName: name}, nil
	}
	var removal core.NodeRemoveOptions
	var removedID string
	s.nodes.removeNodeFn = func(id string, opts core.NodeRemoveOptions) *core.ApiError {
		removal, removedID = opts, id
		return nil
	}

	tt := ui.NewTester(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	if !s.nodes.switcherOpen || !tt.HasText(l10n.TRf("nodes.popover.summary", "online", 2, "total", 2)) {
		t.Fatal("switcher didn't reflect the current node snapshots")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.action.remove")+" · Desk Mac"); ok {
		t.Fatal("local node offered a remove action")
	}

	for _, target := range []struct{ id, oldName, newName string }{
		{core.LocalNodeID, "Desk Mac", "Office Mac"},
		{"node-a", "Linux GPU", "Bench GPU"},
	} {
		if !s.nodes.switcherOpen {
			click(t, tt, l10n.TR("nodes.switcher.list_aria"))
			tt.Frame()
		}
		click(t, tt, l10n.TR("nodes.action.config")+" · "+target.oldName)
		tt.Frame()
		if !s.nodes.configOpen || s.nodes.configNodeID != target.id {
			t.Fatalf("opened the wrong node config: %q", s.nodes.configNodeID)
		}
		s.nodes.configNameDraft = target.newName
		tt.Frame()
		click(t, tt, l10n.TR("nodes.config.rename_save"))
		waitNodeViewUpdates(t, updates)
		node, _ := s.findNode(target.id)
		if node.Record.DisplayName != target.newName {
			t.Fatalf("rename did not update node %s: %q", target.id, node.Record.DisplayName)
		}
		s.nodes.configOpen = false
		tt.Frame()
	}
	if s.nodes.tunnels[0].NodeName != "Bench GPU" || s.nodes.unifiedReports[0].NodeName != "Bench GPU" {
		t.Fatal("rename didn't reach both tunnel and unified report labels")
	}

	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	click(t, tt, l10n.TR("nodes.action.remove")+" · Bench GPU")
	tt.Frame()
	if !s.nodes.removeOpen || !tt.HasText(l10n.TR("nodes.remove.impact_active")) ||
		!tt.HasText(l10n.TRf("nodes.remove.impact_tunnels", "count", 1)) {
		t.Fatal("remove confirmation omitted active view or tunnel impact")
	}
	cacheLabel := l10n.TRf("nodes.remove.clean_reports", "count", 1)
	if s.nodes.removeCleanCache || !tt.HasText(cacheLabel) {
		t.Fatal("remove confirmation must offer an unchecked cache option")
	}
	click(t, tt, cacheLabel)
	click(t, tt, l10n.TR("nodes.remove.confirm"))
	waitNodeViewUpdates(t, updates)
	if removedID != "node-a" || !removal.CleanCachedReports || s.nodes.removeOpen || s.nodes.activeID != core.LocalNodeID {
		t.Fatalf("remove target=%q, options=%+v, active=%q", removedID, removal, s.nodes.activeID)
	}
}

func waitNodeViewUpdates(t *testing.T, updates <-chan func()) {
	t.Helper()
	for i := 0; i < 2; i++ {
		select {
		case update := <-updates:
			update()
		case <-time.After(time.Second):
			t.Fatal("node action did not finish")
		}
	}
}

func TestRemoteLibraryReadsSnapshotsAcrossThreeTabs(t *testing.T) {
	s := remoteFormTestState("library", true)
	node := &s.nodes.snapshots[0]
	node.DeviceSnapshot.Snapshot = json.RawMessage(`{"hardware":{"memory_total_bytes":68719476736,"gpu":{"devices":[{"memory_total_bytes":25769803776}]}},"starter_recommendation":{"definition":"starter-recommendation.v1","status":"recommended","engine":"llama-cpp","model_id":"model-qwen3-4b-q4km","model_title":"Remote recommendation","model_format":"gguf"}}`)
	node.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","models":[{"path":"/srv/models/custom.gguf","name":"Remote installed model","format":"gguf","available":true}],"engines":[{"path":"/srv/engines/llama-server","modified_ns":0}],"roots":[{"path":"/srv/models","kind":"models","disk_usage_bytes":4000,"disk_free_bytes":999999999}],"model_requests_sent":0}`)
	node.Downloads = []core.RemoteDownloadTask{{TaskID: "remote-1", Title: "Remote transfer", State: "downloading", DownloadedBytes: 1000, TotalBytes: 2000}}
	updates := make(chan func(), 2)
	s.updateWindow = func(update func()) { updates <- update }
	var requested core.NodeDownloadStartRequest
	var target string
	s.nodes.startDownloadFn = func(_ context.Context, id string, req core.NodeDownloadStartRequest) (core.RemoteDownloadTask, *core.ApiError) {
		target, requested = id, req
		return core.RemoteDownloadTask{TaskID: "new-transfer", State: "queued"}, nil
	}
	tt := ui.NewTester(s.view, 1280, 1800)
	tt.Frame()
	if !tt.HasText("Remote recommendation") || !tt.HasText("Remote transfer") {
		t.Fatal("recommended tab did not render the active machine's snapshot and download")
	}
	click(t, tt, l10n.TRf("nodes.lib.rec_cta", "node", node.Record.DisplayName))
	waitNodeViewUpdates(t, updates)
	if target != node.Record.NodeID || requested.Kind != "model" || requested.SourceURL == "" || requested.Title != "Remote recommendation" {
		t.Fatalf("recommended download routed incorrectly: node=%q request=%+v", target, requested)
	}
	click(t, tt, l10n.TR("library.tab.models"))
	tt.Frame()
	if s.nodes.remoteTab != libraryTabModels || !tt.HasText("Remote installed model") || !tt.HasText("/srv/models") || !tt.HasText(l10n.TR("nodes.lib.fit.vram")) {
		t.Fatal("model tab did not render remote storage, models and hardware fit")
	}
	click(t, tt, l10n.TR("library.tab.engines"))
	tt.Frame()
	if s.nodes.remoteTab != libraryTabEngines || !tt.HasText("/srv/engines/llama-server") || !tt.HasText(core.PlatformLabel("linux/amd64")) {
		t.Fatal("engine tab did not render installed engines and the target platform")
	}
}
