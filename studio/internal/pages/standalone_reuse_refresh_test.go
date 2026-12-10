package pages

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"testing/quick"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestReusableStandaloneServiceSupportsBinaryLlamaServer(t *testing.T) {
	ggufModel := core.ModelAsset{Name: "Qwen3-8B.gguf", Path: "/models/Qwen3-8B.gguf", Format: "gguf", Available: true}
	binEng := core.EngineAsset{Name: "llama-prism · b9999", Path: "/ws/engines/llama-prism/llama-server"}
	s := newRegistryState("benchmarks", []core.EngineAsset{binEng}, []core.ModelAsset{ggufModel})
	s.checks.Engines[binEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "llama-cpp"}
	s.model, s.engine = ggufModel.Name, binEng.Name

	svc := runningStandaloneSvc("", ggufModel.Name, binEng.Name, "llama-cpp", 8192, 48861)
	svc.Executable, svc.Model, svc.Pid = "llama-server", ggufModel.Path, 5150
	s.managedServices = []core.EngineState{svc}
	if reused, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); !ok || reused.Pid != 5150 || reused.Endpoint != "http://127.0.0.1:48861" {
		t.Fatalf("expected binary llama-server standalone service reused, got ok=%v reused=%+v", ok, reused)
	}

	s.managedServices[0].LANAccess = true
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected LANAccess=true standalone service to require handoff")
	}
	s.managedServices[0].LANAccess, s.managedServices[0].ContextSize = false, 4096
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected context < 8192 standalone service to require handoff")
	}
	s.managedServices[0].ContextSize = 8192

	other := runningStandaloneSvc("other-svc", "other.gguf", binEng.Name, "llama-cpp", 8192, 48862)
	other.Pid = 5151
	s.managedServices = append(s.managedServices, other)
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected multi-service active state to trigger handoff")
	}
	if s.guardStandaloneForBenchmark(func() {}) || !s.standalone.benchmarkConfirm {
		t.Fatal("expected guardStandaloneForBenchmark to open confirmation")
	}
}

func TestReusableStandaloneServiceRequires32KForThinkingPelican(t *testing.T) {
	bigModel := core.ModelAsset{Name: "Qwen4-35B.gguf", Path: "/models/Qwen4-35B.gguf", Format: "gguf", Available: true, ContextLength: ptr(int64(131072))}
	smallModel := core.ModelAsset{Name: "SmolLM-8K.gguf", Path: "/models/SmolLM-8K.gguf", Format: "gguf", Available: true, ContextLength: ptr(int64(8192))}
	localEng := core.EngineAsset{Name: "llama-cpp", Family: "llama-cpp", Kind: "local_installation", Path: "/ws/engines/llama-cpp/installation.json"}

	s := newRegistryState("benchmarks", []core.EngineAsset{localEng}, []core.ModelAsset{bigModel, smallModel})
	s.model, s.engine, s.reasoningMode = bigModel.Name, localEng.Name, core.ReasoningModeOn
	s.progress = &inferyard.WorkspaceProgress{Bundles: []inferyard.BundleProgress{{Bundle: inferyard.DefaultBundlePelican}}}
	s.selectedBundles = map[string]bool{inferyard.DefaultBundlePelican: true}

	svc := runningStandaloneSvc("", bigModel.Name, localEng.Name, "llama-cpp", 8192, 48861)
	svc.Model, svc.Pid = bigModel.Path, 6150
	s.managedServices = []core.EngineState{svc}
	if _, ok := s.reusableStandaloneService(bigModel.Name, localEng.Name); ok || localSummaryContextSize(s) != 32768 {
		t.Fatalf("expected 8K handoff and 32K summary context, got ctx=%d", localSummaryContextSize(s))
	}
	s.managedServices[0].ContextSize = 32768
	if _, ok := s.reusableStandaloneService(bigModel.Name, localEng.Name); !ok {
		t.Fatal("expected 32K standalone service reused for thinking-on pelican")
	}

	s.model, s.managedServices[0].ModelName, s.managedServices[0].Model, s.managedServices[0].ContextSize = smallModel.Name, smallModel.Name, smallModel.Path, 8192
	if _, ok := s.reusableStandaloneService(smallModel.Name, localEng.Name); !ok || localSummaryContextSize(s) != 8192 {
		t.Fatalf("expected 8K model reused with 8192 summary context, got %d", localSummaryContextSize(s))
	}
	s.model, s.reasoningMode, s.managedServices = bigModel.Name, core.ReasoningModeOff, nil
	if got := localSummaryContextSize(s); got != 8192 {
		t.Fatalf("expected thinking-off summary context 8192, got %d", got)
	}

	managedEng := core.EngineAsset{Name: "llama-cpp · b12977", Family: "llama-cpp", Backend: "metal", Path: "/ws/engines/llama-cpp-b12977/llama-server"}
	s.registry.Engines = append(s.registry.Engines, managedEng)
	s.checks.Engines[managedEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "llama-cpp", Mode: "metal"}
	s.engine, s.reasoningMode = managedEng.Name, core.ReasoningModeOn
	if got := launchSummaryLine(s); !strings.Contains(strings.ReplaceAll(got, ",", ""), "32768") {
		t.Fatalf("expected managed llama-cpp launch summary to include 32768, got %q", got)
	}
	s.reasoningMode = core.ReasoningModeOff
	if got := launchSummaryLine(s); !strings.Contains(strings.ReplaceAll(got, ",", ""), "8192") {
		t.Fatalf("expected thinking-off launch summary to include 8192, got %q", got)
	}

	polyEng := core.EngineAsset{Name: "PolyStrata · v0.2", Family: "polystrata", Kind: "local_installation", Path: "/ws/engines/polystrata/installation.json"}
	strataPack := core.ModelAsset{Name: "Qwen4 Pack", Path: "/packs/strata-qwen4.json", Format: "strata_pack", Available: true, ContextLength: ptr(int64(8192))}
	s.registry.Engines = append(s.registry.Engines, polyEng)
	s.registry.Models = append(s.registry.Models, strataPack)
	s.checks.Engines[polyEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "polystrata"}
	s.engine, s.model, s.reasoningMode = polyEng.Name, strataPack.Name, core.ReasoningModeOn
	polySvc := runningStandaloneSvc("", strataPack.Name, polyEng.Name, "polystrata", 8192, 48862)
	polySvc.Model, polySvc.Pid = strataPack.Path, 6151
	s.managedServices = []core.EngineState{polySvc}
	if _, ok := s.reusableStandaloneService(strataPack.Name, polyEng.Name); ok {
		t.Fatal("expected 8K PolyStrata service to require handoff for thinking-on pelican")
	}
	s.reasoningMode, s.managedServices[0].ContextSize = core.ReasoningModeOff, 0
	if _, ok := s.reusableStandaloneService(strataPack.Name, polyEng.Name); ok {
		t.Fatal("expected default 4K PolyStrata service not reused for thinking-off pelican")
	}
	s.managedServices[0].ContextSize = 8192
	if _, ok := s.reusableStandaloneService(strataPack.Name, polyEng.Name); !ok {
		t.Fatal("expected 8K PolyStrata service reused for thinking-off pelican")
	}

	omlxEng := core.EngineAsset{Name: "oMLX · 0.8.5", Family: "omlx", Kind: "local_installation", Path: "/ws/engines/omlx/installation.json"}
	mlxDir := core.ModelAsset{Name: "Qwen3-4B-MLX", Path: "/models/Qwen3-4B-MLX", Format: "directory", QuantFormat: "mlx", Available: true, ContextLength: ptr(int64(65536))}
	s.registry.Engines = append(s.registry.Engines, omlxEng)
	s.registry.Models = append(s.registry.Models, mlxDir)
	s.checks.Engines[omlxEng.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "omlx"}
	s.engine, s.model, s.reasoningMode = omlxEng.Name, mlxDir.Name, core.ReasoningModeOn
	omlxSvc := runningStandaloneSvc("", mlxDir.Name, omlxEng.Name, "omlx", 32768, 48863)
	omlxSvc.Model, omlxSvc.Pid = mlxDir.Path, 6152
	s.managedServices = []core.EngineState{omlxSvc}
	if _, ok := reusableEngineFamily(omlxEng); ok {
		t.Fatal("expected reusableEngineFamily(omlx) to return false")
	}
	if _, ok := s.reusableStandaloneService(mlxDir.Name, omlxEng.Name); ok {
		t.Fatal("expected oMLX standalone service not to be reused for formal benchmark")
	}
	if got := launchSummaryLine(s); !strings.Contains(got, "oMLX") || !strings.Contains(strings.ReplaceAll(got, ",", ""), "32768") {
		t.Fatalf("expected oMLX launch summary with 32768 context, got %q", got)
	}
}

func TestRefreshMaskSuppressesNonTerminalRunStateAndSyncsLiveSpeed(t *testing.T) {
	makeRunEvent := func(state string) core.Event {
		raw, _ := json.Marshal(map[string]any{"task": map[string]any{"task_id": "t1", "state": state}})
		return core.Event{ID: 1, Type: "run.state", Data: raw}
	}
	for _, st := range []string{"starting", "running", "cancelling"} {
		if mask := refreshMaskFor([]core.Event{makeRunEvent(st)}, false); mask != refreshCore {
			t.Fatalf("non-terminal state %q mask = %v, want refreshCore", st, mask)
		}
	}
	wantTerminal := refreshCore | refreshHistory | refreshProgress
	for _, st := range []string{"done", "failed", "cancelled"} {
		if mask := refreshMaskFor([]core.Event{makeRunEvent(st)}, false); mask != wantTerminal {
			t.Fatalf("terminal state %q mask = %v, want %v", st, mask, wantTerminal)
		}
	}

	s := readyState("benchmarks")
	s.speed = &speedWorkspace{context: inferyard.ContextSpeed64K, current: &speedTask{id: "sp-1", stage: speedPreparing}}
	s.syncLiveSpeedCurrent([]core.RunTask{{
		TaskId: "sp-1", Kind: "context_speed", State: "running",
		ContextSpeed: &core.ContextSpeedTask{Model: "m.gguf", Engine: "llama", Context: inferyard.ContextSpeed64K, Stage: "measuring", Completed: 4, Batch: &core.SpeedBatchRef{Path: "/tmp/b"}},
	}})
	if s.speed.current.stage != speedMeasuring || s.speed.current.completed != 4 {
		t.Fatalf("syncLiveSpeedCurrent got %+v", s.speed.current)
	}
}

func TestStandaloneReuseAndLaunchSummaryProperties(t *testing.T) {
	families := []string{"llama-cpp", "vllm", "polystrata", "omlx", "mlx-lm", "ninfer"}
	modes := []string{"", core.ReasoningModeOff, core.ReasoningModeOn}
	knownCtxTiers := []int64{0, 512, 4096, 8192, 16384, 32768, 65536, 131072, 262144}

	prop := func(familyIdx, modeIdx uint8, localInst, hasPelican, hasCore, hasModelCtx bool, modelCtxSeed uint32, hasService bool, serviceCtxSeed uint32, useTierCtx bool) bool {
		family, mode := families[int(familyIdx)%len(families)], modes[int(modeIdx)%len(modes)]
		if family != "llama-cpp" {
			localInst = true
		}
		var modelCtxPtr *int64
		if hasModelCtx {
			v := int64(modelCtxSeed%262144) + 1
			if useTierCtx {
				v = knownCtxTiers[int(modelCtxSeed)%len(knownCtxTiers)]
			}
			if v > 0 {
				modelCtxPtr = &v
			}
		}
		serviceCtx := int64(serviceCtxSeed % 131072)
		if useTierCtx {
			serviceCtx = knownCtxTiers[int(serviceCtxSeed)%len(knownCtxTiers)]
		}

		kind, engPath := "", "/ws/engines/"+family+"/llama-server"
		if localInst {
			kind, engPath = "local_installation", "/ws/engines/"+family+"/installation.json"
		}
		modelFormat := "gguf"
		switch family {
		case "polystrata":
			modelFormat = "strata_pack"
		case "omlx", "mlx-lm", "vllm":
			modelFormat = "directory"
		}
		eng := core.EngineAsset{Name: "eng-" + family, Family: family, Kind: kind, Backend: "metal", Path: engPath}
		model := core.ModelAsset{Name: "TestModel.gguf", Path: "/models/TestModel.gguf", Format: modelFormat, Available: true, ContextLength: modelCtxPtr}

		s := newRegistryState("benchmarks", []core.EngineAsset{eng}, []core.ModelAsset{model})
		s.model, s.engine, s.reasoningMode = model.Name, eng.Name, mode
		s.progress = &inferyard.WorkspaceProgress{Bundles: []inferyard.BundleProgress{{Bundle: inferyard.DefaultBundleCore}, {Bundle: inferyard.DefaultBundlePelican}}}
		s.selectedBundles = map[string]bool{inferyard.DefaultBundleCore: hasCore, inferyard.DefaultBundlePelican: hasPelican}
		if hasService {
			svc := runningStandaloneSvc("", model.Name, eng.Name, family, serviceCtx, 48861)
			svc.Model, svc.Pid = model.Path, 6150
			s.managedServices = []core.EngineState{svc}
		}

		wantReasoningSVG := core.NormalizeReasoningMode(mode) == core.ReasoningModeOn && hasPelican
		expectedForFloor := func(floor int64) int64 {
			var target int64
			switch {
			case wantReasoningSVG:
				target = reasoningSVGDefaultContextSize
			case hasPelican:
				target = defaultBenchmarkContextSize
			default:
				return floor
			}
			if target <= floor {
				return floor
			}
			if modelFormat != "strata_pack" && modelCtxPtr != nil && *modelCtxPtr > 0 && *modelCtxPtr < target {
				return max(floor, *modelCtxPtr)
			}
			return target
		}

		wantMinReuse := expectedForFloor(defaultBenchmarkContextSize)
		if family == "polystrata" {
			wantMinReuse = expectedForFloor(polystrataMinReusableContextSize)
		}
		if got := s.minReusableStandaloneContext(family, model, true); got != wantMinReuse {
			t.Logf("minReusableStandaloneContext mismatch: got=%d want=%d", got, wantMinReuse)
			return false
		}
		reused, ok := s.reusableStandaloneService(model.Name, eng.Name)
		nonReusable := family == "mlx-lm" || family == "omlx" || family == "ninfer"
		effCtx := serviceCtx
		if family == "polystrata" && effCtx <= 0 {
			effCtx = polystrataMinReusableContextSize
		}
		if wantReusable := hasService && !nonReusable && effCtx >= wantMinReuse; ok != wantReusable || (ok && effCtx < wantMinReuse) {
			t.Logf("reusable mismatch: ok=%v want=%v effCtx=%d min=%d", ok, wantReusable, effCtx, wantMinReuse)
			return false
		}
		wantSummaryCtx := expectedForFloor(defaultBenchmarkContextSize)
		if ok && reused.ContextSize > 0 {
			wantSummaryCtx = reused.ContextSize
		}
		if got := localSummaryContextSize(s); got != wantSummaryCtx {
			t.Logf("summary context mismatch: got=%d want=%d", got, wantSummaryCtx)
			return false
		}
		stripped := strings.ReplaceAll(launchSummaryLine(s), ",", "")
		if family != "polystrata" && !strings.Contains(stripped, strconv.FormatInt(wantSummaryCtx, 10)) {
			return false
		}
		return true
	}

	if err := quick.Check(prop, &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(42))}); err != nil {
		t.Fatal(err)
	}
}
