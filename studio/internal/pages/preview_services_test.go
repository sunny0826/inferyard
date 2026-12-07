//go:build ui_debug && !release

package pages

import (
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewMultiServicesUsageProbeAndDiscovery(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.services_multi")))
	tt.Frame()
	s := p.state
	if len(s.activeManagedServices()) != 2 {
		t.Fatalf("expected 2 active managed services, got %d", len(s.activeManagedServices()))
	}
	assertHasTexts(t, tt, "services_multi", "Preview-Model-Q4.gguf", "Preview-Small.gguf", l10n.TR("services.card.badge.adopted"), l10n.TR("services.card.badge.lan"), "ollama", "PID 51802 · http://127.0.0.1:11434")
	if want := l10n.TR("services.card.copy_endpoint") + " · " + l10n.TRf("services.card.lan_listen", "addr", "0.0.0.0:8080"); func() bool { _, ok := tt.Find(want); return !ok }() {
		t.Fatalf("missing LAN endpoint copy button %q", want)
	}

	click(t, tt, l10n.TRf("sidebar.status.services_running_count", "count", 2))
	tt.Frame()
	settleMotion(tt)
	if !s.sidebarServiceOpen || !tt.HasText(":8080") || !tt.HasText(":48858") {
		t.Fatalf("expected sidebar multi-service popover with both ports")
	}
	s.sidebarServiceOpen = false
	tt.Frame()

	click(t, tt, "Preview-Small.gguf")
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("common.usage_examples")+" · Preview-Small.gguf")
	tt.Frame()
	settleMotion(tt)
	if !s.serviceUsage.open || s.serviceUsage.baseURL != "http://127.0.0.1:48858/v1" {
		t.Fatalf("expected usage drawer for Preview-Small.gguf, got %+v", s.serviceUsage)
	}
	click(t, tt, l10n.TR("services.usage.tab.python"))
	tt.Frame()
	assertHasTexts(t, tt, "usage-python", "from openai import OpenAI")
	click(t, tt, l10n.TR("services.usage.copy_code"))
	tt.Frame()
	click(t, tt, l10n.TR("services.usage.test.action"))
	p.advance(500 * time.Millisecond)
	tt.Frame()
	if s.serviceUsage.testResult == nil || !s.serviceUsage.testResult.OK || !tt.HasText(l10n.TRf("services.usage.test.ok", "code", "200", "ms", "128")) {
		t.Fatalf("expected 200 OK endpoint test result, got %+v", s.serviceUsage.testResult)
	}
	p.failNext = true
	click(t, tt, l10n.TR("services.usage.test.action"))
	p.advance(500 * time.Millisecond)
	tt.Frame()
	if s.serviceUsage.testResult == nil || s.serviceUsage.testResult.OK || s.serviceUsage.testResult.StatusCode != 503 || !tt.HasText("service unavailable") {
		t.Fatalf("expected 503 failed endpoint test result, got %+v", s.serviceUsage.testResult)
	}
	s.serviceUsage.open = false
	tt.Frame()
	settleMotion(tt)

	click(t, tt, l10n.TR("common.usage_examples"))
	tt.Frame()
	settleMotion(tt)
	if !s.serviceUsage.open || s.serviceUsage.baseURL != "http://127.0.0.1:11434/v1" || s.serviceUsage.model != "qwen3:8b-q4_K_M" {
		t.Fatalf("unexpected discovered Ollama usage drawer: %+v", s.serviceUsage)
	}
	s.serviceUsage.open = false
	tt.Frame()
	settleMotion(tt)

	for _, stopBtn := range []string{l10n.TR("common.stop") + " · Preview-Small.gguf", l10n.TR("common.stop")} {
		click(t, tt, stopBtn)
		tt.Frame()
		settleMotion(tt)
		click(t, tt, l10n.TR("services.card.stop_confirm_action"))
		p.advance(time.Second)
		tt.Frame()
	}
	if len(s.activeManagedServices()) != 0 || !tt.HasText(l10n.TR("services.empty.title")) {
		t.Fatalf("expected all services stopped and idle card shown: active=%d", len(s.activeManagedServices()))
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewServiceExitedAndOrphanRecovery(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1200, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_exited")))
	tt.Frame()
	s := p.state
	assertHasTexts(t, tt, "service_exited", l10n.TR("services.exited.title"), l10n.TR("services.exited.while_away_badge"), l10n.TR("core.service.exit_hint.oom"), "ggml_metal_buffer_init: failed to allocate buffer (out of memory)")
	click(t, tt, l10n.TR("services.exited.action.adjust_params"))
	tt.Frame()
	settleMotion(tt)
	if !s.serviceParams.open || s.serviceParams.mode != serviceParamsModePreset || s.serviceParams.contextPreset != "32768" {
		t.Fatalf("adjust_params did not populate preset drawer: %+v", s.serviceParams)
	}
	click(t, tt, l10n.TR("common.cancel"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("services.exited.action.restart_same"))
	p.advance(2 * time.Second)
	tt.Frame()
	if len(s.effectiveExitedNotices()) != 0 || len(s.activeManagedServices()) != 1 {
		t.Fatalf("restart_same failed: notices=%d active=%d", len(s.effectiveExitedNotices()), len(s.activeManagedServices()))
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_exited")))
	tt.Frame()
	click(t, tt, l10n.TR("services.exited.action.dismiss"))
	tt.Frame()
	if len(p.state.effectiveExitedNotices()) != 0 || len(p.state.activeManagedServices()) != 0 {
		t.Fatalf("dismiss did not clear exit notice")
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_orphaned")))
	p.state.selectPage("services")
	tt.Frame()
	s = p.state
	if s.engineState.State != "orphaned" || !tt.HasText(l10n.TR("services.orphan.title")) {
		t.Fatalf("expected orphaned service banner: state=%q", s.engineState.State)
	}
	click(t, tt, l10n.TR("engine.orphan.stop"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("engine.orphan.stop_confirm"))
	p.advance(time.Second)
	tt.Frame()
	if s.engineState.State != "stopped" {
		t.Fatalf("expected orphaned service stopped, got %q", s.engineState.State)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewServiceParamsDrawerPresetsPortConflictAndLocalDir(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_params_drawer")))
	tt.Frame()
	settleMotion(tt)
	s := p.state
	if !s.serviceParams.open || s.serviceParams.mode != serviceParamsModeNew {
		t.Fatalf("expected service_params_drawer open in new mode")
	}
	click(t, tt, l10n.TR("services.params.tier.throughput"))
	tt.Frame()
	click(t, tt, l10n.TR("services.params.preset.save_as"))
	tt.Frame()
	settleMotion(tt)
	s.serviceParams.namedPresetDraft = "Fast-Throughput-Preset"
	tt.Frame()
	click(t, tt, l10n.TR("common.save"))
	tt.Frame()
	if s.serviceParams.presetChoice != "Fast-Throughput-Preset" {
		t.Fatalf("expected saved preset selected, got %q", s.serviceParams.presetChoice)
	}
	s.serviceParams.lanAccess = true
	tt.Frame()
	assertHasTexts(t, tt, "lan-warning", l10n.TR("services.params.lan_warning"))
	click(t, tt, l10n.TR("common.action.start_service"))
	p.advance(2 * time.Second)
	tt.Frame()
	if len(s.activeManagedServices()) != 1 || s.activeManagedServices()[0].Port != 48857 || !s.activeManagedServices()[0].LANAccess {
		t.Fatalf("expected LAN service on port 48857: %+v", s.activeManagedServices())
	}
	s.openServiceParamsDrawerForNew()
	s.serviceParams.model = "DeepSeek-R1-Distill-32B-Q4_K_M.gguf"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("common.action.start_service"))
	p.advance(time.Second)
	tt.Frame()
	if len(s.activeManagedServices()) != 1 {
		t.Fatalf("memory-blocked 32B model should not start")
	}
	s.serviceParams.engine = "mlx-lm · 0.32.2"
	tt.Frame()
	s.serviceParams.portText = "48857"
	tt.Frame()
	click(t, tt, l10n.TR("common.action.start_service"))
	p.advance(time.Second)
	tt.Frame()
	if s.failure == nil || s.failure.Code != "engine_port_in_use" {
		t.Fatalf("expected engine_port_in_use, got %+v", s.failure)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.engines_lmstudio_bind")))
	tt.Frame()
	s = p.state
	if !tt.HasText("LM Studio") || s.localPID != "4001" {
		t.Fatalf("expected LM Studio discovery fixture: pid=%q", s.localPID)
	}
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(time.Second)
	tt.Frame()
	if len(s.tasks) == 0 {
		t.Fatalf("expected LM Studio benchmark run queued")
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewRecentServicesRemoveConfirmAndPrune(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.service_params_drawer")))
	s := p.state
	s.serviceParams.open = false
	s.navigateTo("overview", "")
	s.recentServices = append(s.recentServices, core.ServicePreset{Model: "Deleted-Preview-Model.gguf", Engine: s.engine, ContextSize: 8192, LastStartedAt: "2026-11-20T08:00:00Z"})
	tt.Frame()
	settleMotion(tt)

	click(t, tt, l10n.TRf("services.recent.action.prune_unavailable", "count", 1))
	tt.Frame()
	if len(s.recentServices) != 3 {
		t.Fatalf("expected 3 presets after prune, got %d", len(s.recentServices))
	}
	click(t, tt, l10n.TR("services.recent.action.remove")+" · Qwen3-14B-Q4_K_M.gguf")
	tt.Frame()
	if len(s.recentServices) != 2 || s.pendingDeletePreset != nil {
		t.Fatalf("expected default recent entry removed immediately")
	}
	click(t, tt, l10n.TR("services.recent.action.delete_preset")+" · Qwen3-14B-Q4_K_M.gguf · "+l10n.TR("preview.preset.long_ctx_q8"))
	tt.Frame()
	settleMotion(tt)
	if s.pendingDeletePreset == nil || !tt.HasText(l10n.TR("services.recent.delete_preset.title")) {
		t.Fatalf("expected confirmation modal for named preset deletion")
	}
	click(t, tt, l10n.TR("services.recent.delete_preset.confirm"))
	tt.Frame()
	if len(s.recentServices) != 1 || s.pendingDeletePreset != nil {
		t.Fatalf("expected named preset deleted, len=%d", len(s.recentServices))
	}
	assertPreviewHomeClean(t, home)
}
