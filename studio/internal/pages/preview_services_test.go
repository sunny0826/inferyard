//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewMultiServicesUsageProbeAndDiscovery(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.services_multi")))
	tt.Frame()
	s := p.state

	if len(s.activeManagedServices()) != 2 {
		t.Fatalf("expected 2 active managed services, got %d", len(s.activeManagedServices()))
	}
	for _, want := range []string{
		"Preview-Model-Q4.gguf",
		"Preview-Small.gguf",
		l10n.TR("services.card.badge.adopted"),
		l10n.TR("services.card.badge.lan"),
		"ollama",
		"PID 51802 · http://127.0.0.1:11434",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in services_multi scene: %v", want, tt.Texts())
		}
	}
	wantLANCopy := l10n.TR("services.card.copy_endpoint") + " · " + l10n.TRf("services.card.lan_listen", "addr", "0.0.0.0:8080")
	if _, ok := tt.Find(wantLANCopy); !ok {
		t.Fatalf("missing LAN-prefixed endpoint copy button %q in accessibility tree", wantLANCopy)
	}

	// Open sidebar service popover and verify multi-service status summary.
	click(t, tt, l10n.TRf("sidebar.status.services_running_count", "count", 2))
	tt.Frame()
	settleMotion(tt)
	if !s.sidebarServiceOpen || !tt.HasText(":8080") || !tt.HasText(":48858") {
		t.Fatalf("expected sidebar multi-service popover with both ports: open=%v texts=%v", s.sidebarServiceOpen, tt.Texts())
	}
	s.sidebarServiceOpen = false
	tt.Frame()

	// Expand second service card (Preview-Small.gguf) and open its Usage Examples drawer.
	click(t, tt, "Preview-Small.gguf")
	tt.Frame()
	settleMotion(tt)
	usageLabel := l10n.TR("services.card.action.usage") + " · Preview-Small.gguf"
	click(t, tt, usageLabel)
	tt.Frame()
	settleMotion(tt)
	if !s.serviceUsage.open || s.serviceUsage.baseURL != "http://127.0.0.1:48858/v1" {
		t.Fatalf("expected usage drawer for Preview-Small.gguf, got %+v", s.serviceUsage)
	}

	// Switch snippet tabs and verify copy stays in memory.
	click(t, tt, l10n.TR("services.usage.tab.python"))
	tt.Frame()
	if s.serviceUsage.tab != "python" || !tt.HasText("from openai import OpenAI") {
		t.Fatalf("expected Python snippet tab: tab=%q texts=%v", s.serviceUsage.tab, tt.Texts())
	}
	click(t, tt, l10n.TR("services.usage.copy_code"))
	tt.Frame()

	// Trigger live endpoint connectivity probe (success path).
	click(t, tt, l10n.TR("services.usage.test.action"))
	p.advance(500 * time.Millisecond)
	tt.Frame()
	if s.serviceUsage.testResult == nil || !s.serviceUsage.testResult.OK || s.serviceUsage.testResult.StatusCode != 200 {
		t.Fatalf("expected 200 OK endpoint test result, got %+v", s.serviceUsage.testResult)
	}
	if !tt.HasText(l10n.TRf("services.usage.test.ok", "code", "200", "ms", "128")) {
		t.Fatalf("missing 200 OK probe banner in usage drawer: %v", tt.Texts())
	}

	// Trigger endpoint connectivity probe failure via failNext (503 path).
	p.failNext = true
	click(t, tt, l10n.TR("services.usage.test.action"))
	p.advance(500 * time.Millisecond)
	tt.Frame()
	if s.serviceUsage.testResult == nil || s.serviceUsage.testResult.OK || s.serviceUsage.testResult.StatusCode != 503 {
		t.Fatalf("expected 503 failed endpoint test result, got %+v", s.serviceUsage.testResult)
	}
	if !tt.HasText("service unavailable") {
		t.Fatalf("missing 503 failure reason in usage drawer: %v", tt.Texts())
	}
	s.serviceUsage.open = false
	tt.Frame()
	settleMotion(tt)

	// Open Usage Examples for discovered external Ollama service.
	click(t, tt, l10n.TR("services.discovered.usage"))
	tt.Frame()
	settleMotion(tt)
	if !s.serviceUsage.open || s.serviceUsage.baseURL != "http://127.0.0.1:11434/v1" || s.serviceUsage.model != "qwen3:8b-q4_K_M" {
		t.Fatalf("unexpected discovered Ollama usage drawer state: %+v", s.serviceUsage)
	}
	s.serviceUsage.open = false
	tt.Frame()
	settleMotion(tt)

	// Stop only Preview-Small.gguf via per-service confirmation dialog; verify first service remains active.
	click(t, tt, l10n.TR("services.card.action.stop")+" · Preview-Small.gguf")
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("services.card.stop_confirm_action"))
	p.advance(time.Second)
	tt.Frame()
	if len(s.activeManagedServices()) != 1 || s.activeManagedServices()[0].ModelName != "Preview-Model-Q4.gguf" {
		t.Fatalf("expected only Preview-Model-Q4.gguf remaining, got %+v", s.activeManagedServices())
	}

	// Stop the remaining service via its UI stop button + confirmation dialog -> idle card appears.
	click(t, tt, l10n.TR("services.card.action.stop"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("services.card.stop_confirm_action"))
	p.advance(time.Second)
	tt.Frame()
	if len(s.activeManagedServices()) != 0 || !tt.HasText(l10n.TR("services.empty.title")) {
		t.Fatalf("expected all services stopped and idle card shown: active=%d texts=%v", len(s.activeManagedServices()), tt.Texts())
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewServiceExitedAndOrphanRecovery(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1200, 2200)

	// 1. Unexpected OOM exit scene -> inspect log tail & hint -> adjust params -> restart -> clear notice.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_exited")))
	tt.Frame()
	s := p.state
	for _, want := range []string{
		l10n.TR("services.exited.title"),
		l10n.TR("services.exited.while_away_badge"),
		l10n.TR("core.service.exit_hint.oom"),
		"ggml_metal_buffer_init: failed to allocate buffer (out of memory)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in service_exited scene: %v", want, tt.Texts())
		}
	}

	click(t, tt, l10n.TR("services.exited.action.adjust_params"))
	tt.Frame()
	settleMotion(tt)
	if !s.serviceParams.open || s.serviceParams.mode != serviceParamsModePreset || s.serviceParams.contextPreset != "32768" {
		t.Fatalf("adjust_params did not populate preset drawer from exit notice: %+v", s.serviceParams)
	}
	click(t, tt, l10n.TR("services.params.action.cancel"))
	tt.Frame()
	settleMotion(tt)

	click(t, tt, l10n.TR("services.exited.action.restart_same"))
	p.advance(2 * time.Second)
	tt.Frame()
	if len(s.effectiveExitedNotices()) != 0 || len(s.activeManagedServices()) != 1 {
		t.Fatalf("restart_same should clear exit notice and start service: notices=%d active=%d", len(s.effectiveExitedNotices()), len(s.activeManagedServices()))
	}

	// Reload service_exited and verify dismiss action clears notice without starting service.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_exited")))
	tt.Frame()
	s = p.state
	click(t, tt, l10n.TR("services.exited.action.dismiss"))
	tt.Frame()
	if len(s.effectiveExitedNotices()) != 0 || len(s.activeManagedServices()) != 0 {
		t.Fatalf("dismiss did not clear exit notice cleanly: notices=%d active=%d", len(s.effectiveExitedNotices()), len(s.activeManagedServices()))
	}

	// 2. Orphaned service scene -> navigate to Services -> stop orphan via confirmation modal.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_orphaned")))
	p.state.selectPage("services")
	tt.Frame()
	s = p.state
	if s.engineState.State != "orphaned" || !tt.HasText(l10n.TR("services.orphan.title")) {
		t.Fatalf("expected orphaned service banner on services page: state=%q texts=%v", s.engineState.State, tt.Texts())
	}
	click(t, tt, l10n.TR("engine.orphan.stop"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("engine.orphan.stop_confirm"))
	p.advance(time.Second)
	tt.Frame()
	if s.engineState.State != "stopped" {
		t.Fatalf("expected orphaned service stopped in memory, got %q", s.engineState.State)
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewServiceParamsDrawerPresetsPortConflictAndLocalDir(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_params_drawer")))
	tt.Frame()
	settleMotion(tt)
	s := p.state
	if !s.serviceParams.open || s.serviceParams.mode != serviceParamsModeNew {
		t.Fatalf("expected service_params_drawer open in new mode: %+v", s.serviceParams)
	}

	// Switch tuning tier to Throughput and save a named preset.
	click(t, tt, l10n.TR("services.params.tier.throughput"))
	tt.Frame()
	if s.serviceParams.tier != serviceParamsTierThroughput {
		t.Fatalf("expected throughput tier selected, got %q", s.serviceParams.tier)
	}
	click(t, tt, l10n.TR("services.params.preset.save_as"))
	tt.Frame()
	settleMotion(tt)
	s.serviceParams.namedPresetDraft = "Fast-Throughput-Preset"
	tt.Frame()
	click(t, tt, l10n.TR("services.params.preset.save_confirm"))
	tt.Frame()
	if s.serviceParams.presetChoice != "Fast-Throughput-Preset" {
		t.Fatalf("expected saved preset selected, got %q", s.serviceParams.presetChoice)
	}

	// Enable LAN access, verify security warning, and start standalone service.
	s.serviceParams.lanAccess = true
	tt.Frame()
	if !tt.HasText(l10n.TR("services.params.lan_warning")) {
		t.Fatalf("missing LAN warning banner when lanAccess=true: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("services.params.action.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if len(s.activeManagedServices()) != 1 || s.activeManagedServices()[0].Port != 48857 || !s.activeManagedServices()[0].LANAccess {
		t.Fatalf("expected standalone service running on LAN port 48857: %+v", s.activeManagedServices())
	}

	// Selecting a 32B model alongside the running 14B model triggers the memory budget guard (Start disabled).
	s.openServiceParamsDrawerForNew()
	s.serviceParams.model = "DeepSeek-R1-Distill-32B-Q4_K_M.gguf"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("services.params.action.start"))
	p.advance(time.Second)
	tt.Frame()
	if len(s.activeManagedServices()) != 1 {
		t.Fatalf("memory-blocked 32B model should not have started: %+v", s.activeManagedServices())
	}

	// Switch to MLX 14B (fits remaining memory) on occupied port 48857 -> verify engine_port_in_use error.
	s.serviceParams.engine = "MLX-LM · 0.32.2"
	tt.Frame()
	s.serviceParams.portText = "48857"
	tt.Frame()
	click(t, tt, l10n.TR("services.params.action.start"))
	p.advance(time.Second)
	tt.Frame()
	if s.failure == nil || s.failure.Code != "engine_port_in_use" {
		t.Fatalf("expected engine_port_in_use error when requesting occupied port 48857, got %+v", s.failure)
	}

	// Verify local engine + directory model scene and LM Studio bind scene via real UI controls.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.engines_local_and_dir")))
	tt.Frame()
	s = p.state
	mlxLocal := l10n.TRf("preview.engine.local_name", "family", "mlx-lm")
	if !tt.HasText(mlxLocal) {
		t.Fatalf("missing local MLX engine %q in engines_local_and_dir: %v", mlxLocal, tt.Texts())
	}
	click(t, tt, l10n.TR("nav.benchmarks"))
	s.engine, s.model = mlxLocal, "local-weights"
	tt.Frame()
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if len(s.tasks) == 0 {
		t.Fatalf("expected clicking Start Benchmark on local mlx-lm directory model to start task: engine=%+v", s.engineState)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.engines_lmstudio_bind")))
	tt.Frame()
	s = p.state
	if !tt.HasText("LM Studio") || s.localPID != "4001" {
		t.Fatalf("expected LM Studio discovery fixture in engines_lmstudio_bind: pid=%q texts=%v", s.localPID, tt.Texts())
	}
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(time.Second)
	tt.Frame()
	if len(s.tasks) == 0 {
		t.Fatalf("expected clicking Start Benchmark on LM Studio scene to queue run task: engine=%+v", s.engineState)
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewRecentServicesRemoveConfirmAndPrune(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_params_drawer")))
	tt.Frame()
	s := p.state
	s.serviceParams.open = false
	s.recentServices = append(s.recentServices, core.ServicePreset{
		Model:         "Deleted-Preview-Model.gguf",
		Engine:        s.engine,
		ContextSize:   8192,
		LastStartedAt: "2026-11-20T08:00:00Z",
	})
	tt.Frame()
	settleMotion(tt)

	// 1. Prune unavailable removes deleted model without disk IO.
	click(t, tt, l10n.TRf("services.recent.action.prune_unavailable", "count", 1))
	tt.Frame()
	if len(s.recentServices) != 3 {
		t.Fatalf("expected 3 presets after pruning unavailable in preview, got %+v", s.recentServices)
	}

	// 2. Removing default auto entry succeeds immediately without confirmation modal.
	click(t, tt, l10n.TR("services.recent.action.remove")+" · Qwen3-14B-Q4_K_M.gguf")
	tt.Frame()
	if len(s.recentServices) != 2 || s.pendingDeletePreset != nil {
		t.Fatalf("expected default recent entry removed immediately in preview: len=%d pending=%+v", len(s.recentServices), s.pendingDeletePreset)
	}

	// 3. Removing a named preset requires confirmation modal and removes only after confirm.
	presetName := l10n.TR("preview.preset.long_ctx_q8")
	click(t, tt, l10n.TR("services.recent.action.delete_preset")+" · Qwen3-14B-Q4_K_M.gguf · "+presetName)
	tt.Frame()
	settleMotion(tt)
	if s.pendingDeletePreset == nil || !tt.HasText(l10n.TR("services.recent.delete_preset.title")) {
		t.Fatalf("expected confirmation modal for named preset deletion: pending=%+v", s.pendingDeletePreset)
	}
	click(t, tt, l10n.TR("services.recent.delete_preset.confirm"))
	tt.Frame()
	if len(s.recentServices) != 1 || s.pendingDeletePreset != nil {
		t.Fatalf("expected named preset deleted after confirmation in preview: len=%d", len(s.recentServices))
	}

	assertPreviewHomeClean(t, home)
}
