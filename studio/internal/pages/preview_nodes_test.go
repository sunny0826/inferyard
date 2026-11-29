//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func TestPreviewNodeScenesStayInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1200, 2200)

	p.loadScene(previewSceneIndex(t, "节点 · 免 IP 快速配对"))
	tt.Frame()
	if len(p.state.nodes.snapshots) != 3 || !tt.HasText("inferyard join 839-204") || p.state.service != nil {
		t.Fatalf("pairing scene missing zero-IP command or nodes: %+v texts=%v", p.state.nodes, tt.Texts())
	}

	p.loadScene(previewSceneIndex(t, "节点 · 首次安装与跨网段配对"))
	tt.Frame()
	if !tt.HasText("curl -fsSL http://192.168.1.25:48860/839204 | sh") || !tt.HasText("局域网 · 192.168.1.25") {
		t.Fatalf("install pairing scene missing short command or network selector: %v", tt.Texts())
	}

	p.loadScene(previewSceneIndex(t, "节点 · 配对确认卡"))
	tt.Frame()
	click(t, tt, "确认接入并进入该机器")
	if p.state.nodes.activeID != previewWinNodeID || p.state.nodes.addOpen {
		t.Fatalf("pairing approval did not open approved node: active=%q open=%v", p.state.nodes.activeID, p.state.nodes.addOpen)
	}

	p.loadScene(previewSceneIndex(t, "节点 · 远端服务与本地映射"))
	tt.Frame()
	if !tt.HasText("http://127.0.0.1:18001/v1") || len(p.state.nodes.tunnels) != 2 {
		t.Fatalf("remote tunnels missing: %v", tt.Texts())
	}
	click(t, tt, "远端服务日志")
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
	if comparison == nil || comparison.Runs[0].Right.PeakTemperatureCelsius != nil {
		t.Fatalf("expected missing Windows temperature: %+v", comparison)
	}
	run := comparison.Runs[0]
	if run.Left.LatencyP50Ms == nil || run.Left.OutputTokensPerSecond == nil || run.Right.TTFTP50MS != nil || run.RightModel != "Qwen3-32B-Q8_0" {
		t.Fatalf("comparison fixture does not distinguish metrics: %+v", run)
	}
	if !tt.HasText(compareMissing) || !tt.HasText("980.0 ms") || !tt.HasText("31.2 tok/s") || !tt.HasText("Qwen3-32B-Q8_0") {
		t.Fatalf("comparison metrics were not rendered distinctly: %v", tt.Texts())
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewNodeDecisionHooksReceiveExplicitOptions(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, "节点 · 配对确认卡"))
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

func TestPreviewNodeManagementCheckConfigRenameAndRemove(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 1000)

	// Jump from Services via sidebar "管理目标机器" button and verify LeftHeader back navigation.
	p.loadScene(previewSceneIndex(t, "节点 · 远端服务与本地映射"))
	tt.Frame()
	click(t, tt, "管理目标机器")
	tt.Frame()
	if p.state.selected != "settings" || p.state.settingsTab != settingsTabNodes {
		t.Fatalf("expected settings/nodes tab, got selected=%q tab=%d", p.state.selected, p.state.settingsTab)
	}
	click(t, tt, "返回上一页")
	tt.Frame()
	if p.state.selected != "services" {
		t.Fatalf("expected back navigation to return to services, got %q", p.state.selected)
	}

	// Load dedicated Target Machine Management prototype scene (4 multi-platform nodes).
	p.loadScene(previewSceneIndex(t, "节点 · 目标机器管理"))
	tt.Frame()
	if len(p.state.nodes.snapshots) != 4 || !tt.HasText("Mac M3 Max") || !tt.HasText("Win-RTX4090") || !tt.HasText("Lab-H100") || !tt.HasText("DevBox-ROCm") {
		t.Fatalf("expected 4 multi-platform machines in management scene: texts=%v", tt.Texts())
	}
	// Local machine must never expose a delete button.
	if _, hasLocalDelete := tt.AccessByRole(ui.RoleButton, "删除机器 · Mac M3 Max"); hasLocalDelete {
		t.Fatal("local machine must not expose delete button")
	}

	// Open offline Lab-H100 configuration drawer and verify cached dual-H100 hardware specs + reconnect command.
	click(t, tt, "查看机器配置 · Lab-H100")
	tt.Frame()
	if !p.state.nodes.configOpen || !tt.HasText("2× NVIDIA H100 PCIe") || !tt.HasText("inferyard agent run") {
		t.Fatalf("expected offline cached dual-H100 config drawer, open=%v texts=%v", p.state.nodes.configOpen, tt.Texts())
	}
	// Rename Lab-H100 inside configuration drawer.
	p.state.nodes.configNameDraft = "Cluster-H100"
	tt.Frame()
	click(t, tt, "保存名称")
	tt.Frame()
	if !tt.HasText("Cluster-H100 · 机器配置") {
		t.Fatalf("expected drawer title to reflect renamed machine: %v", tt.Texts())
	}
	p.state.nodes.configOpen = false
	tt.Frame()

	// Probe offline Cluster-H100 -> recovers online after virtual clock advance.
	click(t, tt, "检查在线状态 · Cluster-H100")
	p.advance(500 * time.Millisecond)
	tt.Frame()
	nodeAfterProbe, ok := p.state.findManagedNode(previewCloudNodeID)
	if !ok || !nodeAfterProbe.Online || !tt.HasText("在线 · 18 ms") {
		t.Fatalf("expected offline machine probe to recover online with latency, node=%+v texts=%v", nodeAfterProbe, tt.Texts())
	}

	// Simulate probe failure via failNext -> transitions online machine to offline.
	p.failNext = true
	click(t, tt, "检查在线状态 · DevBox-ROCm")
	p.advance(500 * time.Millisecond)
	tt.Frame()
	rocmAfterFail, ok := p.state.findManagedNode(previewROCmNodeID)
	if !ok || rocmAfterFail.Online {
		t.Fatalf("expected failNext probe to mark node offline: %+v", rocmAfterFail)
	}

	// Remove active view machine (Win-RTX4090) without deleting cached reports -> disconnects tunnel and falls back to Local.
	click(t, tt, "删除机器 · Win-RTX4090")
	tt.Frame()
	if !p.state.nodes.removeOpen || !tt.HasText("将立即断开 1 个活跃的本地映射端口。") {
		t.Fatalf("expected remove confirmation with active tunnel impact: %v", tt.Texts())
	}
	click(t, tt, "确认删除")
	tt.Frame()
	if p.state.nodes.activeID != core.LocalNodeID || len(p.state.nodes.tunnels) != 0 || len(p.state.nodes.snapshots) != 3 {
		t.Fatalf("removing active node did not clean tunnel and fall back to local: active=%q tunnels=%d nodes=%d",
			p.state.nodes.activeID, len(p.state.nodes.tunnels), len(p.state.nodes.snapshots))
	}
	if got := p.state.cachedReportCountForNode(previewWinNodeID); got != 1 {
		t.Fatalf("expected cached remote report preserved when checkbox unchecked, got %d", got)
	}

	// Remove Cluster-H100 WITH cached report cleanup checked -> removes cached report copy too.
	click(t, tt, "删除机器 · Cluster-H100")
	tt.Frame()
	p.state.nodes.removeCleanCache = true
	tt.Frame()
	click(t, tt, "确认删除")
	tt.Frame()
	if got := p.state.cachedReportCountForNode(previewCloudNodeID); got != 0 {
		t.Fatalf("expected cached remote report deleted when checkbox checked, got %d", got)
	}

	// Remote Library page renders unified collapsible hardware card consistent with Local Library.
	p.state.selectViewNode(previewROCmNodeID)
	p.state.selected = "library"
	tt.Frame()
	if !tt.HasText("Ubuntu 24.04 · RX 7900 XTX 24GB") {
		t.Fatalf("expected unified hardware card on remote library view: %v", tt.Texts())
	}
	click(t, tt, "展开硬件明细")
	tt.Frame()
	if !tt.HasText("AMD Ryzen 7 7800X3D") {
		t.Fatalf("expected expanded hardware rows on remote library view: %v", tt.Texts())
	}

	assertPreviewHomeClean(t, home)
}
