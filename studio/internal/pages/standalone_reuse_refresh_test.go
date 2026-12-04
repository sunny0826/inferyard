package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestReusableStandaloneServiceSupportsBinaryLlamaServer(t *testing.T) {
	ggufModel := core.ModelAsset{Name: "Qwen3-8B.gguf", Path: "/models/Qwen3-8B.gguf", Format: "gguf", Available: true}
	binEng := core.EngineAsset{Name: "llama-prism · b9999", Family: "", Kind: "", Path: "/ws/engines/llama-prism/llama-server"}

	s := readyState("benchmarks")
	s.serveSupported = true
	s.model = ggufModel.Name
	s.engine = binEng.Name
	s.registry = core.Registry{
		Models:  []core.ModelAsset{ggufModel},
		Engines: []core.EngineAsset{binEng},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			binEng.Name: {State: core.EngineCheckEligible, Family: "llama-cpp"},
		},
	}

	// Matching running binary standalone service (>= 8192 context, loopback) is directly reused.
	s.managedServices = []core.EngineState{{
		ServiceID:   core.ServiceIDFor(ggufModel.Name, binEng.Name),
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "llama-cpp",
		Executable:  "llama-server",
		EngineName:  binEng.Name,
		ModelName:   ggufModel.Name,
		Model:       ggufModel.Path,
		Pid:         5150,
		Port:        48861,
		ContextSize: 8192,
	}}
	reused, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name)
	if !ok || reused.Pid != 5150 || reused.Endpoint != "http://127.0.0.1:48861" {
		t.Fatalf("expected binary llama-server standalone service to be reused, got ok=%v reused=%+v", ok, reused)
	}

	// LANAccess=true (wildcard bind) must NOT be directly reused for formal benchmark; triggers handoff instead.
	s.managedServices[0].LANAccess = true
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected LANAccess=true standalone service to require handoff")
	}
	s.managedServices[0].LANAccess = false

	// ContextSize < 8192 must require handoff.
	s.managedServices[0].ContextSize = 4096
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected context < 8192 standalone service to require handoff")
	}
	s.managedServices[0].ContextSize = 8192

	// Multiple active standalone services must trigger handoff confirmation so competing services are stopped.
	s.managedServices = append(s.managedServices, core.EngineState{
		ServiceID:   "other-svc",
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "llama-cpp",
		EngineName:  binEng.Name,
		ModelName:   "other.gguf",
		Pid:         5151,
		Port:        48862,
		ContextSize: 8192,
	})
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected multi-service active state to trigger handoff rather than silent reuse")
	}
	if s.guardStandaloneForBenchmark(func() {}) || !s.standalone.benchmarkConfirm {
		t.Fatal("expected guardStandaloneForBenchmark to open confirmation when handoff is required")
	}
}

func TestReusableStandaloneServiceRequires32KForThinkingPelican(t *testing.T) {
	ctx128k := int64(131072)
	ctx8k := int64(8192)
	bigModel := core.ModelAsset{Name: "Qwen4-35B.gguf", Path: "/models/Qwen4-35B.gguf", Format: "gguf", Available: true, ContextLength: &ctx128k}
	smallModel := core.ModelAsset{Name: "SmolLM-8K.gguf", Path: "/models/SmolLM-8K.gguf", Format: "gguf", Available: true, ContextLength: &ctx8k}
	localEng := core.EngineAsset{Name: "llama-cpp", Family: "llama-cpp", Kind: "local_installation", Path: "/ws/engines/llama-cpp/installation.json"}

	s := readyState("benchmarks")
	s.serveSupported = true
	s.model = bigModel.Name
	s.engine = localEng.Name
	s.reasoningMode = core.ReasoningModeOn
	s.progress = &inferyard.WorkspaceProgress{
		Bundles: []inferyard.BundleProgress{{Bundle: inferyard.DefaultBundlePelican}},
	}
	s.selectedBundles = map[string]bool{inferyard.DefaultBundlePelican: true}
	s.registry = core.Registry{
		Models:  []core.ModelAsset{bigModel, smallModel},
		Engines: []core.EngineAsset{localEng},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			localEng.Name: {State: core.EngineCheckEligible, Family: "llama-cpp"},
		},
	}

	// 8K standalone service must NOT be reused for thinking-on zh-svg-pelican on a 128K model.
	s.managedServices = []core.EngineState{{
		ServiceID:   core.ServiceIDFor(bigModel.Name, localEng.Name),
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "llama-cpp",
		EngineName:  localEng.Name,
		ModelName:   bigModel.Name,
		Model:       bigModel.Path,
		Pid:         6150,
		Port:        48861,
		ContextSize: 8192,
	}}
	if _, ok := s.reusableStandaloneService(bigModel.Name, localEng.Name); ok {
		t.Fatal("expected 8K standalone service to require handoff for thinking-on zh-svg-pelican")
	}
	if got := localSummaryContextSize(s); got != 32768 {
		t.Fatalf("expected thinking-on pelican summary context 32768, got %d", got)
	}

	// 32K standalone service IS reused directly.
	s.managedServices[0].ContextSize = 32768
	if _, ok := s.reusableStandaloneService(bigModel.Name, localEng.Name); !ok {
		t.Fatal("expected 32K standalone service to be reused for thinking-on zh-svg-pelican")
	}

	// Small 8K-context model clamps target back to 8K so 8K service IS reusable.
	s.model = smallModel.Name
	s.managedServices[0].ModelName = smallModel.Name
	s.managedServices[0].Model = smallModel.Path
	s.managedServices[0].ContextSize = 8192
	if _, ok := s.reusableStandaloneService(smallModel.Name, localEng.Name); !ok {
		t.Fatal("expected 8K standalone service to be reused for 8K-context model")
	}
	if got := localSummaryContextSize(s); got != 8192 {
		t.Fatalf("expected 8K-context model summary context 8192, got %d", got)
	}

	// Turning thinking OFF returns summary context to 8192 on the 128K model.
	s.model = bigModel.Name
	s.reasoningMode = core.ReasoningModeOff
	s.managedServices = nil
	if got := localSummaryContextSize(s); got != 8192 {
		t.Fatalf("expected thinking-off summary context 8192, got %d", got)
	}

	// Managed (non-local_installation) llama-cpp also reports 32768 for thinking-on pelican in launchSummaryLine.
	managedEng := core.EngineAsset{Name: "llama-cpp · b12977", Family: "llama-cpp", Kind: "", Path: "/ws/engines/llama-cpp-b12977/llama-server"}
	s.registry.Engines = append(s.registry.Engines, managedEng)
	s.checks.Engines[managedEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "llama-cpp", Mode: "metal"}
	s.engine = managedEng.Name
	s.reasoningMode = core.ReasoningModeOn
	if got := launchSummaryLine(s); !strings.Contains(strings.ReplaceAll(got, ",", ""), "32768") {
		t.Fatalf("expected managed llama-cpp launch summary to include 32768, got %q", got)
	}
	s.reasoningMode = core.ReasoningModeOff
	if got := launchSummaryLine(s); !strings.Contains(strings.ReplaceAll(got, ",", ""), "8192") {
		t.Fatalf("expected managed llama-cpp thinking-off launch summary to include 8192, got %q", got)
	}

	// PolyStrata strata_pack stores launch --max-context (e.g. 8192) in ContextLength, which must NOT
	// clamp thinking-on pelican down to 8K; and default ContextSize=0 (4K) must not be reused for pelican.
	polyEng := core.EngineAsset{Name: "PolyStrata · v0.2", Family: "polystrata", Kind: "local_installation", Path: "/ws/engines/polystrata/installation.json"}
	strataPack := core.ModelAsset{Name: "Qwen4 Pack", Path: "/packs/strata-qwen4.json", Format: "strata_pack", Available: true, ContextLength: &ctx8k}
	s.registry.Engines = append(s.registry.Engines, polyEng)
	s.registry.Models = append(s.registry.Models, strataPack)
	s.checks.Engines[polyEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "polystrata"}
	s.engine = polyEng.Name
	s.model = strataPack.Name
	s.reasoningMode = core.ReasoningModeOn
	s.managedServices = []core.EngineState{{
		ServiceID:   core.ServiceIDFor(strataPack.Name, polyEng.Name),
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "polystrata",
		EngineName:  polyEng.Name,
		ModelName:   strataPack.Name,
		Model:       strataPack.Path,
		Pid:         6151,
		Port:        48862,
		ContextSize: 8192,
	}}
	if _, ok := s.reusableStandaloneService(strataPack.Name, polyEng.Name); ok {
		t.Fatal("expected 8K PolyStrata service to require handoff for thinking-on zh-svg-pelican even when strata_pack ContextLength=8192")
	}
	s.reasoningMode = core.ReasoningModeOff
	s.managedServices[0].ContextSize = 0
	if _, ok := s.reusableStandaloneService(strataPack.Name, polyEng.Name); ok {
		t.Fatal("expected default 4K (ContextSize=0) PolyStrata service not to be reused for thinking-off zh-svg-pelican")
	}
	s.managedServices[0].ContextSize = 8192
	if _, ok := s.reusableStandaloneService(strataPack.Name, polyEng.Name); !ok {
		t.Fatal("expected 8K PolyStrata service to be reused for thinking-off zh-svg-pelican")
	}

	// LM Studio launch summary must not fabricate a context size controlled by external LM Studio.
	lmsEng := core.EngineAsset{Name: "LM Studio", Family: "lmstudio", Kind: "local_installation", Path: "/ws/engines/lmstudio/installation.json"}
	s.registry.Engines = append(s.registry.Engines, lmsEng)
	s.checks.Engines[lmsEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "lmstudio"}
	s.engine = lmsEng.Name
	s.model = bigModel.Name
	s.reasoningMode = core.ReasoningModeOn
	if got := launchSummaryLine(s); strings.Contains(strings.ReplaceAll(got, ",", ""), "32768") || strings.Contains(strings.ReplaceAll(got, ",", ""), "8192") {
		t.Fatalf("expected LM Studio launch summary to omit fabricated context, got %q", got)
	}
}

func TestRefreshMaskSuppressesNonTerminalRunStateAndSyncsLiveSpeed(t *testing.T) {
	makeRunEvent := func(state string) core.Event {
		raw, _ := json.Marshal(map[string]any{"task": map[string]any{"task_id": "t1", "state": state}})
		return core.Event{ID: 1, Type: "run.state", Data: raw}
	}

	for _, st := range []string{"starting", "running", "cancelling"} {
		mask := refreshMaskFor([]core.Event{makeRunEvent(st)}, false)
		if mask != refreshCore {
			t.Fatalf("expected non-terminal state %q to trigger refreshCore only, got %v", st, mask)
		}
	}

	for _, st := range []string{"done", "failed", "cancelled"} {
		mask := refreshMaskFor([]core.Event{makeRunEvent(st)}, false)
		want := refreshCore | refreshHistory | refreshProgress
		if mask != want {
			t.Fatalf("expected terminal state %q to trigger %v, got %v", st, want, mask)
		}
	}

	// Verify live context-speed progress updates in-memory without refreshHistory.
	s := readyState("benchmarks")
	s.speed = &speedWorkspace{
		context: inferyard.ContextSpeed64K,
		current: &speedTask{id: "sp-1", stage: speedPreparing},
	}
	s.syncLiveSpeedCurrent([]core.RunTask{{
		TaskId: "sp-1",
		Kind:   "context_speed",
		State:  "running",
		ContextSpeed: &core.ContextSpeedTask{
			Model:     "m.gguf",
			Engine:    "llama",
			Context:   inferyard.ContextSpeed64K,
			Stage:     "measuring",
			Completed: 4,
			Batch:     &core.SpeedBatchRef{Path: "/tmp/b"},
		},
	}})
	if s.speed.current.stage != speedMeasuring || s.speed.current.completed != 4 {
		t.Fatalf("expected syncLiveSpeedCurrent to update stage=measuring completed=4, got %+v", s.speed.current)
	}
}
