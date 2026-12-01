package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

// sweepLauncherState opens the launcher in parameter-grid mode; combo tests switch the mode themselves.
func sweepLauncherState() *viewState {
	s := sweepLauncherBaseState()
	s.sweepState().mode = sweepModeParams
	return s
}

func sweepLauncherBaseState() *viewState {
	maxCtx := int64(32768)
	size := int64(4 << 30)
	return &viewState{
		selected: "benchmarks", loaded: true,
		engine: "llama.cpp", model: "tiny.gguf",
		speed:    &speedWorkspace{sweep: true},
		progress: &inferyard.WorkspaceProgress{NextAction: "prepare_candidate", Bundles: []inferyard.BundleProgress{{Bundle: core.SweepBundle}, {Bundle: "zh-svg-pelican"}}},
		ready: core.Readiness{
			CLI:       core.InferyardProbe{Status: "ok"},
			Workspace: core.DirectoryReadiness{Initialized: true},
			Results:   core.DirectoryReadiness{Exists: true},
			Models:    core.DirectoryReadiness{Exists: true},
		},
		checks: core.EngineCheckOverview{
			Supported: true,
			Engines:   map[string]core.EngineEligibility{"llama.cpp": {State: core.EngineCheckEligible}},
		},
		registry: core.Registry{
			Engines: []core.EngineAsset{
				{Name: "llama.cpp", Family: "llama-cpp", Path: "/engines/llama-server"},
				{Name: "vLLM", Family: "vllm", Path: "/engines/vllm"},
				{Name: "PolyStrata", Family: "polystrata", Kind: "local_installation"},
			},
			Models: []core.ModelAsset{
				{Name: "tiny.gguf", Format: "gguf", Available: true, SizeBytes: &size, ContextLength: &maxCtx, Path: "/models/tiny.gguf"},
			},
		},
		recentServices: []core.ServicePreset{{PresetName: "daily", Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 8192, ExtraArgs: []string{"-ctk", "f16", "--keep"}}},
	}
}

func TestSweepLauncherBuildsAxesPlanAndBase(t *testing.T) {
	s := sweepLauncherState()
	l := s.sweepState()
	l.values[core.RunParamKVCacheType] = map[string]bool{"f16": true, "q8_0": true}
	l.values[core.RunParamFlashAttn] = map[string]bool{"off": true}
	axes := s.sweepAxes()
	if len(axes) != 2 || axes[0].Field != core.RunParamFlashAttn || axes[1].Field != core.RunParamKVCacheType || !slices.Equal(axes[1].Values, []string{"f16", "q8_0"}) {
		t.Fatalf("axes %+v", axes)
	}
	s.refreshSweepPlan()
	if l.planErr != nil || l.plan == nil || len(l.plan.Items) != 2 || sweepPendingCount(l.plan) != 1 {
		t.Fatalf("plan %+v err %v", l.plan, l.planErr)
	}
	if excluded := l.plan.Items[1]; excluded.Reason != core.SweepExcludeInvalidCombo {
		t.Fatalf("q8_0 with FA off not excluded: %+v", excluded)
	}
	l.presetChoice, l.tier = "daily", serviceParamsTierMemory
	base := s.sweepBaseRequest()
	if base.PresetName != "daily" || strings.Join(base.ExtraArgs, " ") != "-fa on -ctk q8_0 -ctv q8_0 --keep" || base.ContextSize != 32768 {
		t.Fatalf("tier base %+v", base)
	}
	l.tier = ""
	base = s.sweepBaseRequest()
	if base.PresetName != "daily" || strings.Join(base.ExtraArgs, " ") != "-ctk f16 --keep" {
		t.Fatalf("named preset base %+v", base)
	}
	s.ready.CLI.Status = "missing"
	if s.sweepStartBlockReason() == "" {
		t.Fatal("start allowed without environment")
	}
}

func TestSweepLauncherRendersAndBlocksUnsupportedEngine(t *testing.T) {
	s := sweepLauncherState()
	s.sweepState().values[core.SweepAxisContextSize] = map[string]bool{"8192": true, "16384": true}
	tt := ui.NewTester(func(c *ui.Context) { s.sweepSelection(c) }, 1280, 1200)
	tt.Frame()
	if s.sweepState().plan == nil || len(s.sweepState().plan.Items) != 2 {
		t.Fatalf("render did not plan: %+v", s.sweepState().plan)
	}
	s.engine = "PolyStrata"
	tt.Frame()
	if axes := s.sweepAxes(); len(axes) != 0 {
		t.Fatalf("unsupported engine produced axes %+v", axes)
	}
	if opts := sweepAxisOptions(core.SweepAxisContextSize, core.ModelAsset{ContextLength: ptrInt64(16384)}, true); len(opts) == 0 || opts[len(opts)-1].value != "16384" {
		t.Fatalf("context options not clamped: %+v", opts)
	}
}

func TestSweepLauncherFixesPresetSwitchTierContextAndManualBase(t *testing.T) {
	s := sweepLauncherState()
	bigCtx := int64(131072)
	size := int64(4 << 30)
	s.registry.Models = append(s.registry.Models, core.ModelAsset{Name: "other.gguf", Format: "gguf", Available: true, SizeBytes: &size, ContextLength: &bigCtx, Path: "/models/other.gguf"})
	s.recentServices = append(s.recentServices,
		core.ServicePreset{PresetName: "", Model: "other.gguf", Engine: "llama.cpp", ContextSize: 32768, ExtraArgs: []string{"-np", "4"}},
		core.ServicePreset{PresetName: "huge", Model: "other.gguf", Engine: "llama.cpp", ContextSize: 131072},
	)
	l := s.sweepState()
	l.presetChoice = "daily"
	// Switch to model B without "daily": must fall back to B's default preset (32768), not recommended.
	s.model = "other.gguf"
	base := s.sweepBaseRequest()
	if l.presetChoice != "" || base.ContextSize != 32768 {
		t.Fatalf("expected fallback to default preset ctx 32768, got choice=%q ctx=%d", l.presetChoice, base.ContextSize)
	}
	if _, fixed, ok := sweepFixedSlotInfo("llama-cpp", base); !ok || fixed != "-np 4" {
		t.Fatalf("expected fixed -np 4, got %q ok=%v", fixed, ok)
	}
	// Memory tier on 131072-ctx preset must match drawer (32768, not 131072).
	l.presetChoice, l.tier = "huge", serviceParamsTierMemory
	if got := s.sweepBaseRequest().ContextSize; got != 32768 {
		t.Fatalf("memory tier ctx = %d, want 32768", got)
	}
	// Manual base args apply to every planned item.
	l.presetChoice, l.tier = "", ""
	l.baseContext, l.baseExtraArgs = "6144", "--batch-size 128"
	l.values[core.RunParamFlashAttn] = map[string]bool{"on": true}
	s.refreshSweepPlan()
	if l.plan == nil || len(l.plan.Items) != 1 || l.plan.Items[0].Request.ContextSize != 6144 || !slices.Contains(l.plan.Items[0].Request.ExtraArgs, "--batch-size") {
		t.Fatalf("manual base not applied: %+v", l.plan)
	}
	if _, fixed, ok := sweepFixedSlotInfo("vllm", core.StandaloneStartRequest{ExtraArgs: []string{"--max-num-seqs", "8"}}); !ok || fixed != "--max-num-seqs 8" {
		t.Fatalf("expected vllm fixed --max-num-seqs 8, got %q", fixed)
	}
}

func TestSweepLauncherOptionsValidationCacheAndETA(t *testing.T) {
	// Axis options cover small context models, partial GPU layers, and all vLLM KV dtypes.
	smallOpts := sweepAxisOptions(core.SweepAxisContextSize, core.ModelAsset{ContextLength: ptrInt64(2048)}, true)
	if len(smallOpts) != 2 || smallOpts[0].value != "1024" || smallOpts[1].value != "2048" {
		t.Fatalf("small context options: %+v", smallOpts)
	}
	gpuOpts := sweepAxisOptions(core.RunParamGPULayers, core.ModelAsset{}, false)
	var gpuVals []string
	for _, o := range gpuOpts {
		gpuVals = append(gpuVals, o.value)
	}
	if !slices.Contains(gpuVals, "16") || !slices.Contains(gpuVals, "32") {
		t.Fatalf("missing partial gpu layers: %v", gpuVals)
	}
	dtypeOpts := sweepAxisOptions(core.RunParamKVCacheDtype, core.ModelAsset{}, false)
	var dtypes []string
	for _, o := range dtypeOpts {
		dtypes = append(dtypes, o.value)
	}
	for _, want := range []string{"auto", "fp8", "fp8_e4m3", "fp8_e5m2"} {
		if !slices.Contains(dtypes, want) {
			t.Fatalf("missing vllm kv dtype %q in %v", want, dtypes)
		}
	}

	// Memory formatting never shows equal values when estimated > available.
	est, avail := formatSweepMemoryPair(8.04, 8.01)
	if est != "8.04" || avail != "8.01" {
		t.Fatalf("formatSweepMemoryPair(8.04, 8.01) = %q, %q", est, avail)
	}

	// Speed floor validation rejects <=0, NaN, Inf.
	for _, bad := range []string{"-1", "0", "NaN", "Inf", "-Inf", "abc"} {
		if _, ok := parseSweepSpeedFloor(bad); ok {
			t.Fatalf("speed floor %q accepted", bad)
		}
	}
	if v, ok := parseSweepSpeedFloor("25.5"); !ok || v != 25.5 {
		t.Fatalf("valid speed floor rejected: %v %v", v, ok)
	}

	// Cache key is deterministic for pointer fields (Threads) and invalidates on hardware snapshot change.
	s := sweepLauncherState()
	threads := 8
	s.recentServices[0].Threads = &threads
	l := s.sweepState()
	l.presetChoice, l.tier = "daily", serviceParamsTierMemory
	l.values[core.RunParamFlashAttn] = map[string]bool{"on": true}
	req1 := core.SweepPlanRequest{Base: s.sweepBaseRequest(), Axes: s.sweepAxes()}
	req2 := core.SweepPlanRequest{Base: s.sweepBaseRequest(), Axes: s.sweepAxes()}
	k1, k2 := s.sweepPlanCacheKey(req1), s.sweepPlanCacheKey(req2)
	if k1 != k2 {
		t.Fatalf("cache key unstable across pointer allocations:\n%s\n%s", k1, k2)
	}
	s.device.Snapshot = json.RawMessage(`{"gpu":{"vram_free_gb":12}}`)
	if k3 := s.sweepPlanCacheKey(req2); k3 == k2 {
		t.Fatal("cache key ignored hardware snapshot update")
	}

	// Engine in checking state blocks start with checking message, not preflight.
	s.refreshSweepPlan()
	s.checks.Engines["llama.cpp"] = core.EngineEligibility{State: core.EngineCheckChecking}
	if reason := s.sweepStartBlockReason(); reason == "" {
		t.Fatal("checking engine allowed sweep start")
	}
	s.checks.Engines["llama.cpp"] = core.EngineEligibility{State: core.EngineCheckEligible}
	if reason := s.sweepStartBlockReason(); reason != "" {
		t.Fatalf("eligible engine blocked: %q", reason)
	}
	// Workflow view renders cleanly with sweep tab active (hiding non-zh-core bundles).
	wf := ui.NewTester(func(c *ui.Context) { s.workflowView(c) }, 1280, 1200)
	wf.Frame()

	// History ETA estimation matches real scanner status ("complete"), ModelPath and EngineFamily.
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	t1 := time.Date(2026, 11, 30, 10, 2, 0, 0, time.UTC).Format(time.RFC3339Nano)
	mDisplay, mPath, eAdapter, eFamily, bName := "tiny", "/models/tiny.gguf", "local_openai_v1", "llama-cpp", core.SweepBundle
	s.history.StandaloneRuns = []core.RunSummary{{
		Status: "complete", ModelName: &mDisplay, ModelPath: &mPath,
		Engine: &eAdapter, EngineFamily: &eFamily, Bundle: &bName, StartedAt: &t0, FinishedAt: &t1,
	}}
	eta, ok := s.sweepEstimatedDuration(3)
	if !ok || eta != 6*time.Minute {
		t.Fatalf("eta = %v ok=%v, want 6m", eta, ok)
	}

	// A remote node keeps Best Config available; it is blocked only while the node is offline.
	s.nodes.snapshots = []core.NodeSnapshot{{Record: core.NodeRecord{NodeID: "node-remote-1"}, Online: true}}
	s.nodes.activeID = "node-remote-1"
	s.speed.sweep = true
	tt := ui.NewTester(func(c *ui.Context) { s.speedTypeSwitch(c) }, 800, 200)
	tt.Frame()
	if !s.speed.sweep || s.sweepNodeBlockReason() != "" {
		t.Fatalf("online remote node lost Best Config: sweep=%v reason=%q", s.speed.sweep, s.sweepNodeBlockReason())
	}
	s.nodes.snapshots[0].Online = false
	if s.sweepNodeBlockReason() == "" {
		t.Fatal("offline remote node accepted a batch")
	}
}

func ptrInt64(v int64) *int64 { return &v }
