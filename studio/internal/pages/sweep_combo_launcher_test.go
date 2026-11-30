package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func TestSweepComboLauncherPlansPairsAndPerFamilyRound2(t *testing.T) {
	s := sweepLauncherBaseState()
	s.checks.Engines["vLLM"] = core.EngineEligibility{State: core.EngineCheckEligible}
	s.registry.Models = append(s.registry.Models, core.ModelAsset{Name: "qwen-hf", Format: "directory", Available: true})
	l := s.sweepState()
	if l.mode != sweepModeCombo {
		t.Fatalf("best-config tab should open on combo mode, got %q", l.mode)
	}
	tt := ui.NewTester(func(c *ui.Context) { s.sweepModeSwitch(c) }, 1280, 1400)
	tt.Frame()
	if reason := s.sweepComboBlockReason(); reason == "" {
		t.Fatal("start allowed with nothing picked")
	}
	cl := &l.combo
	cl.engines["llama.cpp"], cl.engines["vLLM"] = true, true
	cl.models["tiny.gguf"], cl.models["qwen-hf"] = true, true
	llama, _ := cl.familyState("llama-cpp")
	llama[core.RunParamFlashAttn] = map[string]bool{"on": true, "off": true}
	vllm, _ := cl.familyState("vllm")
	vllm[core.RunParamGPUMemoryUtil] = map[string]bool{"0.85": true, "0.90": true, "0.95": true}
	tt.Frame()
	if cl.plan == nil || len(cl.plan.Items) != 4 {
		t.Fatalf("plan %+v err %v", cl.plan, cl.planErr)
	}
	pending := 0
	for _, it := range cl.plan.Items {
		if it.Status == core.SweepItemPending {
			pending++
		} else if it.Reason != core.SweepExcludeIncompatible {
			t.Fatalf("unexpected exclusion %+v", it)
		}
	}
	if pending != 2 || cl.plan.Round2Max != 5 {
		t.Fatalf("pending %d round2 max %d", pending, cl.plan.Round2Max)
	}
	req, _, _, reason := s.sweepComboRequest()
	if reason != "" || len(req.Round2Axes) != 2 || req.Round2Axes[0].Family != "llama-cpp" || req.Round2Axes[1].Family != "vllm" {
		t.Fatalf("request %+v reason %q", req, reason)
	}
	if reason := s.sweepComboBlockReason(); reason != "" {
		t.Fatalf("valid combo blocked: %s", reason)
	}
	cl.promoteK = "0"
	if reason := s.sweepComboBlockReason(); reason == "" {
		t.Fatal("K=0 accepted")
	}
}
