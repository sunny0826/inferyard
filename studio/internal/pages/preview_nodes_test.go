//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"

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
