package pages

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"testing/quick"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestStandaloneReuseAndLaunchSummaryProperties(t *testing.T) {
	families := []string{"llama-cpp", "vllm", "polystrata", "lmstudio", "mlx-lm", "ninfer"}
	modes := []string{"", core.ReasoningModeOff, core.ReasoningModeOn}
	knownCtxTiers := []int64{0, 512, 4096, 8192, 16384, 32768, 65536, 131072, 262144}

	prop := func(
		familyIdx uint8,
		modeIdx uint8,
		localInst bool,
		hasPelican bool,
		hasCore bool,
		hasModelCtx bool,
		modelCtxSeed uint32,
		hasService bool,
		serviceCtxSeed uint32,
		useTierCtx bool,
	) bool {
		family := families[int(familyIdx)%len(families)]
		mode := modes[int(modeIdx)%len(modes)]

		// Managed (non-local_installation) engines only apply to llama-cpp.
		if family != "llama-cpp" {
			localInst = true
		}

		var modelCtxPtr *int64
		if hasModelCtx {
			var v int64
			if useTierCtx {
				v = knownCtxTiers[int(modelCtxSeed)%len(knownCtxTiers)]
			} else {
				v = int64(modelCtxSeed%262144) + 1
			}
			if v > 0 {
				modelCtxPtr = &v
			}
		}

		var serviceCtx int64
		if useTierCtx {
			serviceCtx = knownCtxTiers[int(serviceCtxSeed)%len(knownCtxTiers)]
		} else {
			serviceCtx = int64(serviceCtxSeed % 131072)
		}

		kind := ""
		engPath := "/ws/engines/" + family + "/llama-server"
		if localInst {
			kind = "local_installation"
			engPath = "/ws/engines/" + family + "/installation.json"
		}
		modelFormat := "gguf"
		if family == "polystrata" {
			modelFormat = "strata_pack"
		}
		eng := core.EngineAsset{Name: "eng-" + family, Family: family, Kind: kind, Path: engPath}
		model := core.ModelAsset{
			Name:          "TestModel.gguf",
			Path:          "/models/TestModel.gguf",
			Format:        modelFormat,
			Available:     true,
			ContextLength: modelCtxPtr,
		}

		s := readyState("benchmarks")
		s.serveSupported = true
		s.model = model.Name
		s.engine = eng.Name
		s.reasoningMode = mode
		s.progress = &inferyard.WorkspaceProgress{
			Bundles: []inferyard.BundleProgress{
				{Bundle: inferyard.DefaultBundleCore},
				{Bundle: inferyard.DefaultBundlePelican},
			},
		}
		s.selectedBundles = map[string]bool{
			inferyard.DefaultBundleCore:    hasCore,
			inferyard.DefaultBundlePelican: hasPelican,
		}
		s.registry = core.Registry{
			Models:  []core.ModelAsset{model},
			Engines: []core.EngineAsset{eng},
		}
		s.checks = core.EngineCheckOverview{
			Supported: true,
			Engines: map[string]core.EngineEligibility{
				eng.Name: {State: core.EngineCheckEligible, Family: family, Mode: "metal"},
			},
		}
		if hasService {
			s.managedServices = []core.EngineState{{
				ServiceID:   core.ServiceIDFor(model.Name, eng.Name),
				State:       "running",
				Origin:      core.EngineOriginStandalone,
				Family:      family,
				EngineName:  eng.Name,
				ModelName:   model.Name,
				Model:       model.Path,
				Pid:         6150,
				Port:        48861,
				ContextSize: serviceCtx,
			}}
		}

		// Reference CLI/Studio context policy:
		// thinking ON + pelican -> 32768; thinking OFF + pelican -> 8192; otherwise floor.
		// Non-strata_pack models clamp upward targets to model.ContextLength when known.
		wantReasoningSVG := mode == core.ReasoningModeOn && hasPelican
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
			t.Logf("minReusableStandaloneContext mismatch: got=%d want=%d (family=%s mode=%s pelican=%v modelCtx=%v)",
				got, wantMinReuse, family, mode, hasPelican, modelCtxPtr)
			return false
		}

		reused, ok := s.reusableStandaloneService(model.Name, eng.Name)
		nonReusableFamily := family == "lmstudio" || family == "mlx-lm" || family == "ninfer"
		effectiveSvcCtx := serviceCtx
		if family == "polystrata" && effectiveSvcCtx <= 0 {
			effectiveSvcCtx = polystrataMinReusableContextSize
		}
		wantReusable := hasService && !nonReusableFamily && effectiveSvcCtx >= wantMinReuse
		if ok != wantReusable {
			t.Logf("reusable mismatch: ok=%v want=%v (family=%s serviceCtx=%d minReuse=%d)",
				ok, wantReusable, family, serviceCtx, wantMinReuse)
			return false
		}
		if ok && effectiveSvcCtx < wantMinReuse {
			t.Logf("reused service effective context %d < min %d", effectiveSvcCtx, wantMinReuse)
			return false
		}

		wantSummaryCtx := expectedForFloor(defaultBenchmarkContextSize)
		if ok && reused.ContextSize > 0 {
			wantSummaryCtx = reused.ContextSize
		}
		gotSummaryCtx := localSummaryContextSize(s)
		if gotSummaryCtx != wantSummaryCtx {
			t.Logf("summary context mismatch: got=%d want=%d (reused=%v serviceCtx=%d)",
				gotSummaryCtx, wantSummaryCtx, ok, serviceCtx)
			return false
		}

		// Launch summary line embeds the resolved context for InferYard-controlled engines,
		// and omits fabricated context for external LM Studio.
		line := launchSummaryLine(s)
		stripped := strings.ReplaceAll(line, ",", "")
		wantToken := strconv.FormatInt(wantSummaryCtx, 10)
		if family == "lmstudio" {
			if strings.Contains(stripped, "32768") || strings.Contains(stripped, "8192") {
				t.Logf("LM Studio launchSummaryLine %q must not fabricate context", line)
				return false
			}
		} else if family != "polystrata" {
			if !strings.Contains(stripped, wantToken) {
				t.Logf("launchSummaryLine %q missing resolved context %s (family=%s local=%v)",
					line, wantToken, family, localInst)
				return false
			}
		}
		return true
	}

	cfg := &quick.Config{
		MaxCount: 500,
		Rand:     rand.New(rand.NewSource(42)),
	}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}
