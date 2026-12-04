//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func TestPreviewNodeScenesStayInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1200, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing")))
	tt.Frame()
	if len(p.state.nodes.snapshots) != 3 || !tt.HasText("inferyard join 839-204") || p.state.service != nil {
		t.Fatalf("pairing scene missing zero-IP command or nodes: %+v texts=%v", p.state.nodes, tt.Texts())
	}
	click(t, tt, l10n.TR("nodes.pairing.copy"))
	tt.Frame()
	if p.state.nodes.copiedCommand != "inferyard join 839-204" {
		t.Fatalf("expected copied zero-IP CLI command, got %q", p.state.nodes.copiedCommand)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing_install")))
	tt.Frame()
	settleMotion(tt)
	if !tt.HasText("curl -fsSL http://192.168.1.25:48860/839204 | sh") || !tt.HasText("局域网 · 192.168.1.25") {
		t.Fatalf("install pairing scene missing short command or network selector: %v", tt.Texts())
	}
	click(t, tt, "Windows")
	tt.Frame()
	if p.state.nodes.pairOS != 1 || !tt.HasText("irm http://192.168.1.25:48860/839204 | iex") {
		t.Fatalf("switching pairing OS to Windows did not update bootstrap command: os=%d texts=%v", p.state.nodes.pairOS, tt.Texts())
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing_confirm")))
	tt.Frame()
	click(t, tt, "确认接入并进入该机器")
	if p.state.nodes.activeID != previewWinNodeID || p.state.nodes.addOpen {
		t.Fatalf("pairing approval did not open approved node: active=%q open=%v", p.state.nodes.activeID, p.state.nodes.addOpen)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_services")))
	tt.Frame()
	if !tt.HasText("http://127.0.0.1:18001/v1") || len(p.state.nodes.tunnels) != 2 {
		t.Fatalf("remote tunnels missing: %v", tt.Texts())
	}
	click(t, tt, "日志")
	tt.Frame()
	if !tt.HasText("preview logs for qwen-win") || p.state.service != nil {
		t.Fatalf("remote service logs did not use in-memory preview data: %v", tt.Texts())
	}
	localServices := append([]core.EngineState(nil), p.state.managedServices...)
	p.state.selectViewNode(core.LocalNodeID)
	p.state.selectViewNode(previewWinNodeID)
	if len(p.state.nodes.tunnels) != 2 || len(localServices) != len(p.state.managedServices) {
		t.Fatal("preview node switching interrupted services or tunnels")
	}
	p.state.closeTunnel("tunnel-cloud")
	if len(p.state.nodes.tunnels) != 1 {
		t.Fatal("preview close tunnel did not stay in memory")
	}

	p.loadScene(previewSceneIndex(t, "报告 · 跨机同屏并排对比"))
	tt.Frame()
	comparison := p.state.nodes.comparison
	if comparison == nil || len(comparison.Runs) != 1 {
		t.Fatalf("expected comparison runs: %+v", comparison)
	}
	run := comparison.Runs[0]
	if run.Left.LatencyP50Ms == nil || run.Left.OutputTokensPerSecond == nil || run.Left.PeakMemoryBytes == nil || run.RightModel != "Qwen3-32B-Q8_0" {
		t.Fatalf("comparison fixture does not distinguish metrics: %+v", run)
	}
	if !tt.HasText(compareMissing) || !tt.HasText("980.0 ms") || !tt.HasText("31.2 tok/s") || !tt.HasText("Qwen3-32B-Q8_0") {
		t.Fatalf("comparison metrics were not rendered distinctly: %v", tt.Texts())
	}
	if tt.HasText("峰值工作集") || tt.HasText("峰值温度") || tt.HasText("TTFT") {
		t.Fatalf("dead comparison rows rendered: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("reports.detail.back"))
	tt.Frame()
	if p.state.nodes.compareOpen {
		t.Fatal("expected back button to exit cross-machine report comparison")
	}

	// Machine Configuration & Offline Snapshot drawer scene -> rename offline node in memory.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_config_drawer")))
	tt.Frame()
	settleMotion(tt)
	if !p.state.nodes.configOpen || p.state.nodes.configNodeID != previewCloudNodeID {
		t.Fatalf("expected nodes_config_drawer open for %q, got open=%v id=%q", previewCloudNodeID, p.state.nodes.configOpen, p.state.nodes.configNodeID)
	}
	p.state.nodes.configNameDraft = "Cloud-A100-Renamed"
	tt.Frame()
	click(t, tt, l10n.TR("nodes.config.rename_save"))
	tt.Frame()
	if cloud, ok := p.state.findNode(previewCloudNodeID); !ok || cloud.Record.DisplayName != "Cloud-A100-Renamed" {
		t.Fatalf("expected offline node renamed in memory, got %+v", cloud.Record)
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewNodeDecisionHooksReceiveExplicitOptions(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing_confirm")))
	var pairing remote.PairingDecision
	p.state.nodes.decidePairingFn = func(decision remote.PairingDecision) (core.NodeRecord, *core.ApiError) {
		pairing = decision
		return core.NodeRecord{NodeID: previewWinNodeID}, nil
	}
	p.state.nodes.approveRequestID = "pair-preview"
	p.state.nodes.approveDisplayName = "Custom-4090"
	p.state.submitPairingDecision(previewPairingRequest(), remote.PairingApprove)
	if pairing.Option != remote.PairingApprove || pairing.DisplayName != "Custom-4090" {
		t.Fatalf("unexpected preview pairing decision: %+v", pairing)
	}
}

func TestPreviewSwitcherPopoverManagementAndRemoteLibrary(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 1400)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_library")))
	tt.Frame()

	// Primary navigation must NOT contain duplicate "机器" button.
	if _, dupNav := tt.AccessByRole(ui.RoleButton, "机器"); dupNav {
		t.Fatal("primary navigation must not duplicate machine switcher")
	}

	// Verify remote library renders hardware-aware recommendation and active remote download on Win-RTX4090.
	if !tt.HasText("Qwen3.8-Flash-Next Coder (IQ1_M)") || !tt.HasText("Qwen3-14B-Q4_K_M.gguf") {
		t.Fatalf("expected remote recommendation and active download on Win-RTX4090: %v", tt.Texts())
	}

	// Advance virtual clock so seeded remote download completes and lands in installed models.
	p.advance(5 * time.Second)
	tt.Frame()
	win, _ := p.state.findNode(previewWinNodeID)
	winAssets := nodeAssetScan(win)
	if activeNodeDownloadCount(win) != 0 || len(winAssets.Models) != 2 {
		t.Fatalf("expected seeded remote download to complete: tasks=%+v models=%+v", win.Downloads, winAssets.Models)
	}

	// Switch to remote Models tab, add a remote model directory, and verify VRAM fit badges.
	click(t, tt, "模型")
	tt.Frame()
	if !tt.HasText(l10n.TR("nodes.lib.fit.vram")) {
		t.Fatalf("expected VRAM fit badge in remote model catalog: %v", tt.Texts())
	}
	click(t, tt, "添加远端模型目录")
	tt.Frame()
	p.state.nodes.addDirDraft = `E:\LLM-Models`
	tt.Frame()
	click(t, tt, "添加目录")
	tt.Frame()
	win, _ = p.state.findNode(previewWinNodeID)
	if len(win.Record.ExtraModelsRoots) != 1 || !tt.HasText(`E:\LLM-Models`) {
		t.Fatalf("expected added remote model root: %+v", win.Record.ExtraModelsRoots)
	}

	// Open top-left machine switcher popover -> inspect, probe, and remove machines directly inside popover.
	click(t, tt, "可用机器")
	tt.Frame()
	if !p.state.nodes.switcherOpen || !tt.HasText("已接入机器") || !tt.HasText("3/4 在线") {
		t.Fatalf("expected rich switcher popover open with 4 machines: open=%v texts=%v", p.state.nodes.switcherOpen, tt.Texts())
	}
	if _, hasLocalDelete := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.action.remove")+" · Mac M3 Max"); hasLocalDelete {
		t.Fatal("local machine must not expose delete button in switcher popover")
	}

	// Open offline Lab-H100 configuration drawer from popover -> verify cached 2x H100 snapshot + rename.
	click(t, tt, "查看机器配置 · Lab-H100")
	tt.Frame()
	if !p.state.nodes.configOpen || !tt.HasText("2× NVIDIA H100 PCIe") || !tt.HasText("inferyard agent run") {
		t.Fatalf("expected offline cached dual-H100 config drawer: %v", tt.Texts())
	}
	p.state.nodes.configNameDraft = "Cluster-H100"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, "保存名称")
	tt.Frame()
	if !tt.HasText("Cluster-H100 · 机器配置") {
		t.Fatalf("expected renamed machine title in config drawer: %v", tt.Texts())
	}
	p.state.nodes.configOpen = false
	tt.Frame()

	// Re-open switcher popover -> probe offline Cluster-H100 -> recovers online (4/4 online).
	click(t, tt, "可用机器")
	tt.Frame()
	click(t, tt, "检查在线状态 · Cluster-H100")
	p.advance(500 * time.Millisecond)
	tt.Frame()
	h100, ok := p.state.findNode(previewCloudNodeID)
	if !ok || !h100.Online || !tt.HasText("4/4 在线") {
		t.Fatalf("expected Cluster-H100 to recover online inside popover: node=%+v texts=%v", h100, tt.Texts())
	}

	// Remove active machine (Win-RTX4090) from popover -> warns about active tunnel and falls back to Local.
	click(t, tt, l10n.TR("nodes.action.remove")+" · Win-RTX4090")
	tt.Frame()
	if !p.state.nodes.removeOpen || !tt.HasText("将立即断开 1 个活跃的本地映射端口。") {
		t.Fatalf("expected remove dialog with tunnel impact: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("nodes.remove.confirm"))
	tt.Frame()
	if p.state.nodes.activeID != core.LocalNodeID || len(p.state.nodes.tunnels) != 0 || len(p.state.nodes.snapshots) != 3 {
		t.Fatalf("expected removing active node to close tunnel and fall back to local: active=%q tunnels=%d nodes=%d",
			p.state.nodes.activeID, len(p.state.nodes.tunnels), len(p.state.nodes.snapshots))
	}

	// Local machine also supports renaming in configuration drawer and updates sidebar switcher immediately.
	click(t, tt, "当前机器配置")
	tt.Frame()
	if !p.state.nodes.configOpen || !tt.HasText("Mac M3 Max · 机器配置") {
		t.Fatalf("expected local machine config drawer open: %v", tt.Texts())
	}
	p.state.nodes.configNameDraft = "Office-Mac"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, "保存名称")
	tt.Frame()
	if !tt.HasText("Office-Mac · 机器配置") || !tt.HasText("Office-Mac") {
		t.Fatalf("expected renamed local machine across drawer and switcher: %v", tt.Texts())
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewRemoteDownloadCanRetryAndCancelInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_library")))
	s := p.state
	node := s.activeNode()
	req, ok := remoteCustomModelRequest("https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf", core.DownloadSourceModelScope)
	if !ok || req.Source != core.DownloadSourceHuggingFace {
		t.Fatalf("remote source did not follow the URL: %+v", req)
	}
	req.TotalBytes = 3 << 30
	p.failNext = true
	s.requestNodeDownload(node, req, nil)
	node = s.activeNode()
	failed := node.Downloads[len(node.Downloads)-1]
	retry, ok := s.nodeDownloadRetryRequest(node, failed)
	if failed.State != "failed" || !ok || !retry.Resume || retry.SourceURL != req.SourceURL {
		t.Fatalf("failed transfer cannot be retried with the same source: task=%+v request=%+v", failed, retry)
	}
	s.requestNodeDownload(node, retry, nil)
	p.advance(700 * time.Millisecond)
	node = s.activeNode()
	active := node.Downloads[len(node.Downloads)-1]
	if active.State != "downloading" || active.DownloadedBytes == 0 {
		t.Fatalf("retry did not advance on the virtual clock: %+v", active)
	}
	s.cancelRemoteDownload(node, active.TaskID)
	p.advance(5 * time.Second)
	node = s.activeNode()
	cancelled := node.Downloads[len(node.Downloads)-1]
	if cancelled.State != "cancelled" || cancelled.DownloadedBytes != active.DownloadedBytes {
		t.Fatalf("cancelled transfer kept progressing: %+v", cancelled)
	}
	if remoteModelInstalled(nodeAssetScan(node), req.Title) {
		t.Fatal("cancelled download appeared in installed model assets")
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewRemoteUnifiedEngineUpdateServicesAndBenchmarks(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 1600)

	// 1. Remote Library -> Engines tab shows update badge & performs one-click upgrade in memory.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_library")))
	tt.Frame()
	click(t, tt, l10n.TR("library.tab.engines"))
	tt.Frame()
	if !tt.HasText("llama-cpp · b8500-cuda") || !tt.HasText(l10n.TRf("models.engine.update_available", "version", "b9000")) {
		t.Fatalf("expected remote engine update badge on Win-RTX4090: %v", tt.Texts())
	}
	click(t, tt, l10n.TRf("models.engine.action.update_label", "name", "llama-cpp · b8500-cuda"))
	p.advance(5 * time.Second)
	tt.Frame()
	if !tt.HasText("llama-cpp · b9000-cuda") || tt.HasText("llama-cpp · b8500-cuda") {
		t.Fatalf("expected in-memory engine upgrade to replace b8500 with b9000: %v", tt.Texts())
	}

	// 2. Remote Services -> unified "运行模型" drawer launches service in memory.
	p.state.selected = "services"
	tt.Frame()
	click(t, tt, l10n.TR("services.page.action.start_model"))
	tt.Frame()
	if !p.state.serviceParams.open || p.state.serviceParams.model == "" || p.state.serviceParams.engine == "" {
		t.Fatalf("expected unified service params drawer populated on remote node: %+v", p.state.serviceParams)
	}
	p.state.serviceParams.model = "Qwen3-14B-Q4_K_M"
	p.state.serviceParams.engine = "llama-cpp · b9000-cuda"
	tt.Frame()
	p.state.serviceParams.gpuLayersText = "0"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("services.params.action.start"))
	tt.Frame()
	win, _ := p.state.findNode(previewWinNodeID)
	if len(win.Services) < 2 {
		t.Fatalf("expected newly started remote service in memory, got %+v", win.Services)
	}

	// 3. Remote Benchmarks -> unified wizard launches both standard candidate_run and Context Speed in memory.
	p.state.selected = "benchmarks"
	tt.Frame()
	click(t, tt, l10n.TR("benchmarks.action.new"))
	tt.Frame()
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	tt.Frame()
	if p.state.detailID == "" || !tt.HasText(p.state.detailID) {
		t.Fatalf("expected remote candidate benchmark to enter unified detailView: detailID=%q texts=%v", p.state.detailID, tt.Texts())
	}

	// Clear active job so Context Speed is unblocked, then run Context Speed to completion.
	p.state.previewNodeSnapshot(previewWinNodeID).Jobs = nil
	p.state.openRemoteNewBenchmark()
	p.state.speed.selected = true
	p.state.speed.typeTab, p.state.speed.typeTabSeen = 1, 1
	p.state.engine = "llama-cpp · b9000-cuda"
	tt.Frame()
	click(t, tt, l10n.TR("speed.action.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if p.state.speed.current == nil || p.state.speed.current.active() || p.state.speed.current.completed != 5 || p.state.service != nil {
		t.Fatalf("expected remote Context Speed to finish cleanly in memory: cur=%+v", p.state.speed.current)
	}

	assertPreviewHomeClean(t, home)
}
