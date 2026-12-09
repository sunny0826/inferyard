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
	home, p, tt := newPreviewEnv(t, 1200, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing")))
	tt.Frame()
	if len(p.state.nodes.snapshots) != 3 || !tt.HasText("inferyardd node join 839-204") || p.state.service != nil {
		t.Fatalf("pairing scene missing zero-IP command or nodes")
	}
	click(t, tt, l10n.TR("nodes.pairing.copy"))
	tt.Frame()
	if p.state.nodes.copiedCommand != "inferyardd node join 839-204" {
		t.Fatalf("expected copied CLI command, got %q", p.state.nodes.copiedCommand)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing_install")))
	tt.Frame()
	settleMotion(tt)
	assertHasTexts(t, tt, "nodes_pairing_install", "curl -fsSL http://192.168.1.25:48860/839204 | sh", l10n.TR("common.lan")+" · 192.168.1.25")
	click(t, tt, "Windows")
	tt.Frame()
	if p.state.nodes.pairOS != 1 || !tt.HasText("irm http://192.168.1.25:48860/839204 | iex") {
		t.Fatalf("switching pairing OS to Windows failed: os=%d", p.state.nodes.pairOS)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing_confirm")))
	tt.Frame()
	click(t, tt, l10n.TR("nodes.pairing.approve"))
	if p.state.nodes.activeID != previewWinNodeID || p.state.nodes.addOpen {
		t.Fatalf("pairing approval failed: active=%q open=%v", p.state.nodes.activeID, p.state.nodes.addOpen)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_services")))
	tt.Frame()
	if !tt.HasText("http://127.0.0.1:18001/v1") || len(p.state.nodes.tunnels) != 2 {
		t.Fatalf("remote tunnels missing")
	}
	click(t, tt, l10n.TR("services.card.action.log"))
	tt.Frame()
	if !tt.HasText("preview logs for qwen-win") || p.state.service != nil {
		t.Fatalf("remote logs did not use preview data")
	}
	p.state.selectViewNode(core.LocalNodeID)
	p.state.selectViewNode(previewWinNodeID)
	p.state.closeTunnel("tunnel-cloud")
	if len(p.state.nodes.tunnels) != 1 {
		t.Fatal("preview close tunnel did not stay in memory")
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_report_compare")))
	tt.Frame()
	assertHasTexts(t, tt, "nodes_report_compare", compareMissing, "980.0 ms", "31.2 tok/s", "Qwen3-32B-Q8_0")
	for _, dead := range []string{"峰值工作集", "峰值温度", "TTFT"} {
		if tt.HasText(dead) {
			t.Fatalf("dead comparison row %q rendered", dead)
		}
	}
	click(t, tt, l10n.TR("reports.detail.back"))
	tt.Frame()
	if p.state.nodes.compareOpen {
		t.Fatal("expected back button to exit cross-machine report comparison")
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_config_drawer")))
	tt.Frame()
	settleMotion(tt)
	if !p.state.nodes.configOpen || p.state.nodes.configNodeID != previewCloudNodeID {
		t.Fatalf("expected nodes_config_drawer open for %q", previewCloudNodeID)
	}
	p.state.nodes.configNameDraft = "Cloud-A100-Renamed"
	tt.Frame()
	click(t, tt, l10n.TR("nodes.config.rename_save"))
	tt.Frame()
	if cloud, ok := p.state.findNode(previewCloudNodeID); !ok || cloud.Record.DisplayName != "Cloud-A100-Renamed" {
		t.Fatalf("expected offline node renamed, got %+v", cloud.Record)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewNodeDecisionHooksReceiveExplicitOptions(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_pairing_confirm")))
	var pairing remote.PairingDecision
	p.state.nodes.decidePairingFn = func(d remote.PairingDecision) (core.NodeRecord, *core.ApiError) {
		pairing = d
		return core.NodeRecord{NodeID: previewWinNodeID}, nil
	}
	p.state.nodes.approveRequestID, p.state.nodes.approveDisplayName = "pair-preview", "Custom-4090"
	p.state.submitPairingDecision(previewPairingRequest(), remote.PairingApprove)
	if pairing.Option != remote.PairingApprove || pairing.DisplayName != "Custom-4090" {
		t.Fatalf("unexpected pairing decision: %+v", pairing)
	}
}

func TestPreviewSwitcherPopoverManagementAndRemoteLibrary(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1280, 1400)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_library")))
	tt.Frame()
	if _, dupNav := tt.AccessByRole(ui.RoleButton, l10n.TR("reports.detail.profile.machine")); dupNav {
		t.Fatal("primary navigation must not duplicate machine switcher")
	}
	assertHasTexts(t, tt, "remote_library", l10n.TR("models.catalog.spot.primary_badge"), "Qwen3-14B-Q4_K_M.gguf")
	p.advance(5 * time.Second)
	tt.Frame()
	win, _ := p.state.findNode(previewWinNodeID)
	if activeNodeDownloadCount(win) != 0 || len(nodeAssetScan(win).Models) != 2 {
		t.Fatalf("expected seeded remote download completed: tasks=%+v", win.Downloads)
	}

	click(t, tt, l10n.TR("nav.models"))
	tt.Frame()
	assertHasTexts(t, tt, "remote-models", l10n.TR("models.catalog.fit.optimal"))
	click(t, tt, l10n.TR("nodes.lib.add_model_dir"))
	tt.Frame()
	p.state.nodes.addDirDraft = `E:\LLM-Models`
	tt.Frame()
	click(t, tt, l10n.TR("nodes.lib.add_dir_confirm"))
	tt.Frame()
	win, _ = p.state.findNode(previewWinNodeID)
	if len(win.Record.ExtraModelsRoots) != 1 || !tt.HasText(`E:\LLM-Models`) {
		t.Fatalf("expected added remote model root: %+v", win.Record.ExtraModelsRoots)
	}

	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	if !p.state.nodes.switcherOpen || !tt.HasText(l10n.TRf("nodes.popover.summary", "online", 3, "total", 4)) {
		t.Fatalf("expected switcher popover open with 4 machines")
	}
	requireRole(t, tt, ui.RoleButton, l10n.TR("nodes.switcher.add"))
	if _, hasLocalDel := tt.AccessByRole(ui.RoleButton, l10n.TR("nodes.action.remove")+" · Mac M3 Max"); hasLocalDel {
		t.Fatal("local machine must not expose delete button")
	}
	click(t, tt, l10n.TR("nodes.action.config")+" · Lab-H100")
	tt.Frame()
	assertHasTexts(t, tt, "h100-config", "2× NVIDIA H100 PCIe", "inferyardd node connect")
	p.state.nodes.configNameDraft = "Cluster-H100"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("nodes.config.rename_save"))
	tt.Frame()
	assertHasTexts(t, tt, "h100-renamed", l10n.TRf("nodes.config.title", "node", "Cluster-H100"))
	p.state.nodes.configOpen = false
	tt.Frame()

	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	click(t, tt, l10n.TR("nodes.action.check")+" · Cluster-H100")
	p.advance(500 * time.Millisecond)
	tt.Frame()
	if h100, ok := p.state.findNode(previewCloudNodeID); !ok || !h100.Online || !tt.HasText(l10n.TRf("nodes.popover.summary", "online", 4, "total", 4)) {
		t.Fatalf("expected Cluster-H100 online: %+v", h100)
	}
	click(t, tt, l10n.TR("nodes.action.remove")+" · Win-RTX4090")
	tt.Frame()
	assertHasTexts(t, tt, "remove-dialog", l10n.TRf("nodes.remove.impact_tunnels", "count", 1))
	click(t, tt, l10n.TR("nodes.remove.confirm"))
	tt.Frame()
	if p.state.nodes.activeID != core.LocalNodeID || len(p.state.nodes.tunnels) != 0 || len(p.state.nodes.snapshots) != 3 {
		t.Fatalf("expected fallback to local after removing active node")
	}
	click(t, tt, l10n.TR("nodes.action.config_current"))
	tt.Frame()
	p.state.nodes.configNameDraft = "Office-Mac"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("nodes.config.rename_save"))
	tt.Frame()
	assertHasTexts(t, tt, "local-renamed", l10n.TRf("nodes.config.title", "node", "Office-Mac"))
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
		t.Fatalf("remote source did not follow URL: %+v", req)
	}
	req.TotalBytes = 3 << 30
	p.failNext = true
	s.requestNodeDownload(node, req, nil)
	node = s.activeNode()
	failed := node.Downloads[len(node.Downloads)-1]
	retry, ok := s.nodeDownloadRetryRequest(node, failed)
	if failed.State != "failed" || !ok || !retry.Resume {
		t.Fatalf("failed transfer cannot retry: %+v", failed)
	}
	s.requestNodeDownload(node, retry, nil)
	p.advance(700 * time.Millisecond)
	node = s.activeNode()
	active := node.Downloads[len(node.Downloads)-1]
	if active.State != "downloading" || active.DownloadedBytes == 0 {
		t.Fatalf("retry did not advance: %+v", active)
	}
	s.cancelRemoteDownload(node, active.TaskID)
	p.advance(5 * time.Second)
	node = s.activeNode()
	if cancelled := node.Downloads[len(node.Downloads)-1]; cancelled.State != "cancelled" || cancelled.DownloadedBytes != active.DownloadedBytes || remoteModelInstalled(nodeAssetScan(node), req.Title) {
		t.Fatalf("cancelled transfer did not stop cleanly: %+v", cancelled)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewRemoteUnifiedEngineUpdateServicesAndBenchmarks(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1280, 1600)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.nodes_remote_library")))
	tt.Frame()
	click(t, tt, l10n.TR("nav.engines"))
	tt.Frame()
	assertHasTexts(t, tt, "remote-engines", "llama-cpp · b8500-cuda", l10n.TRf("models.engine.update_available", "version", "b9000"))
	click(t, tt, l10n.TRf("models.engine.action.update_label", "name", "llama-cpp · b8500-cuda"))
	p.advance(5 * time.Second)
	tt.Frame()
	if !tt.HasText("llama-cpp · b9000-cuda") || tt.HasText("llama-cpp · b8500-cuda") {
		t.Fatalf("expected b8500 upgraded to b9000")
	}

	p.state.selected = "services"
	tt.Frame()
	click(t, tt, l10n.TR("common.action.start_model"))
	tt.Frame()
	p.state.serviceParams.model = "Qwen3-14B-Q4_K_M"
	p.state.serviceParams.engine = "llama-cpp · b9000-cuda"
	tt.Frame()
	p.state.serviceParams.gpuLayersText = "0"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("common.action.start_service"))
	tt.Frame()
	if win, _ := p.state.findNode(previewWinNodeID); len(win.Services) < 2 {
		t.Fatalf("expected newly started remote service, got %+v", win.Services)
	}

	p.state.selected = "benchmarks"
	tt.Frame()
	click(t, tt, l10n.TR("benchmarks.action.new"))
	tt.Frame()
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	tt.Frame()
	if p.state.detailID == "" || !tt.HasText(p.state.detailID) {
		t.Fatalf("expected remote benchmark in detailView: %q", p.state.detailID)
	}

	p.state.previewNodeSnapshot(previewWinNodeID).Jobs = nil
	p.state.openRemoteNewBenchmark()
	p.state.speed.selected, p.state.speed.typeTab, p.state.speed.typeTabSeen, p.state.engine = true, 1, 1, "llama-cpp · b9000-cuda"
	tt.Frame()
	click(t, tt, l10n.TR("speed.action.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if p.state.speed.current == nil || p.state.speed.current.active() || p.state.speed.current.completed != 5 || p.state.service != nil {
		t.Fatalf("expected remote Context Speed completed: %+v", p.state.speed.current)
	}
	assertPreviewHomeClean(t, home)
}

func TestPairingFallbackCommandAndPythonRuntimeUnavailableError(t *testing.T) {
	if got := resolvedCLICommand(&remote.PairingSession{FormattedCode: "839-204"}, 0); got != "inferyardd node join 839-204" {
		t.Fatalf("fallback CLI command = %q, want %q", got, "inferyardd node join 839-204")
	}
	for _, locale := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		t.Run(locale, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(locale))
			msg, ok := humanKnown("python_runtime_unavailable")
			if !ok || isRawCodeLeak(msg, "python_runtime_unavailable") {
				t.Fatalf("python_runtime_unavailable missing clean copy for %s: ok=%v msg=%q", locale, ok, msg)
			}
		})
	}
}
