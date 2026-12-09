package pages

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestMain(m *testing.M) {
	if os.Getenv("INFERYARD_TEST_FAKE_UV") == "1" {
		os.Exit(runFakeUVHelper(os.Args[1:]))
	}
	if os.Getenv("MYGO_LOCALE") == "" {
		_ = os.Setenv("MYGO_LOCALE", l10n.LanguageZhHans)
	}
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	code := m.Run()
	restore()
	os.Exit(code)
}

func ptr[T any](v T) *T { return &v }

func testUI(view func(*ui.Context), width, height int) *ui.Tester {
	return ui.NewTesterWith(func(c *ui.Context) {
		design.SetMotionInstant(c, true)
		view(c)
	}, width, height, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
}

func renderThemed(view func(*ui.Context), width, height int) *ui.Tester {
	return testUI(func(c *ui.Context) {
		ui.Themed(c, studioTheme(c)).Fill().Children(func() { view(c) })
	}, width, height)
}

func settleMotion(tt *ui.Tester) { tt.Advance(time.Second) }

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func testState() viewState {
	return viewState{
		navigationViewState: navigationViewState{selected: "dashboard"},
		settingsViewState:   settingsViewState{settingsLoaded: true},
		refreshRuntimeState: refreshRuntimeState{
			loaded: true,
			ready: core.Readiness{
				CLI:       core.InferyardProbe{Status: "ok", Version: ptr("1.0")},
				Workspace: core.DirectoryReadiness{Initialized: true},
				Results:   core.DirectoryReadiness{Exists: true},
				Models:    core.DirectoryReadiness{Exists: true},
			},
		},
		benchmarksViewState: benchmarksViewState{
			denied: map[string]bool{},
			progress: &inferyard.WorkspaceProgress{
				NextAction: "bind",
				Bundles: []inferyard.BundleProgress{
					{Bundle: "zh-core", Phase: "run_complete", BoundPath: ptr("/w/bound/zh-core-1")},
					{Bundle: "zh-svg-pelican", Phase: "bound_missing"},
				},
			},
		},
	}
}

func readyState(selected string) *viewState {
	return &viewState{
		navigationViewState: navigationViewState{selected: selected},
		benchmarksViewState: benchmarksViewState{denied: map[string]bool{}},
		refreshRuntimeState: refreshRuntimeState{
			loaded: true,
			ready: core.Readiness{
				CLI:       core.InferyardProbe{Status: "ok"},
				Workspace: core.DirectoryReadiness{Initialized: true},
				Results:   core.DirectoryReadiness{Exists: true},
				Models:    core.DirectoryReadiness{Exists: true},
			},
		},
	}
}

func remoteFormTestState(page string, online bool) *viewState {
	s := readyState(page)
	s.nodes.activeID = "node-a"
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: "node-a", DisplayName: "Linux GPU", Platform: "linux/amd64"},
		Online: online,
	}}
	s.nodes.reportsLoaded = true
	return s
}

func twoNodeSnapshots(localName, remoteID, remoteName string, remoteOnline bool) []core.NodeSnapshot {
	return []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: localName}, Online: true},
		{Record: core.NodeRecord{NodeID: remoteID, DisplayName: remoteName}, Online: remoteOnline},
	}
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTestService(t *testing.T, settings core.UserSettings, execFn func(context.Context, string, ...string) (inferyard.Execution, error)) (*core.Service, string) {
	t.Helper()
	dir := t.TempDir()
	if settings.WorkspaceRoot == nil {
		settings.WorkspaceRoot = &dir
	}
	settingsPath := filepath.Join(dir, "settings.json")
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, settingsPath, raw)
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := core.New(ctx, core.Options{SettingsPath: settingsPath, Execute: execFn})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = svc.Shutdown(context.Background())
	})
	return svc, dir
}

func setTestCoreVersion(t *testing.T, v string) {
	t.Helper()
	prev := core.Version
	core.Version = v
	t.Cleanup(func() { core.Version = prev })
}

func setTestFontSize(t *testing.T, size string) {
	t.Helper()
	prev := activeFontSize()
	if size != "" {
		setActiveFontSize(size)
	}
	t.Cleanup(func() { setActiveFontSize(prev) })
}

func withWindowUpdates(s *viewState, cap int) func(t *testing.T, count int) {
	updates := make(chan func(), cap)
	s.updateWindow = func(fn func()) { updates <- fn }
	return func(t *testing.T, count int) {
		t.Helper()
		for i := range count {
			select {
			case upd := <-updates:
				upd()
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out waiting for window update %d/%d", i+1, count)
			}
		}
	}
}

func eligibleChecks(engines ...core.EngineAsset) core.EngineCheckOverview {
	m := make(map[string]core.EngineEligibility, len(engines))
	for _, e := range engines {
		m[e.Name] = core.EngineEligibility{State: core.EngineCheckEligible, Family: e.Family, Mode: e.Backend}
	}
	return core.EngineCheckOverview{Supported: true, Engines: m}
}

func newRegistryState(page string, engines []core.EngineAsset, models []core.ModelAsset) *viewState {
	s := readyState(page)
	s.serveSupported = true
	s.registry = core.Registry{Engines: engines, Models: models}
	s.checks = eligibleChecks(engines...)
	return s
}

func runningStandaloneSvc(id, model, engine, family string, ctx int64, port int) core.EngineState {
	if id == "" {
		id = core.ServiceIDFor(model, engine)
	}
	return core.EngineState{
		ServiceID:   id,
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      family,
		EngineName:  engine,
		ModelName:   model,
		ContextSize: ctx,
		Port:        port,
	}
}

func requireFind(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing element %q", label)
	}
	return r
}

func requireRole(t *testing.T, tt *ui.Tester, role ui.Role, label string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing %v %q", role, label)
	}
	return info
}

func requireNoRole(t *testing.T, tt *ui.Tester, role ui.Role, label string) {
	t.Helper()
	if info, ok := tt.AccessByRole(role, label); ok {
		t.Fatalf("unexpected %v %q: %+v", role, label, info)
	}
}

func requireTexts(t *testing.T, tt *ui.Tester, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !tt.HasText(w) {
			t.Fatalf("missing text %q in %v", w, tt.Texts())
		}
	}
}

func requireNoTexts(t *testing.T, tt *ui.Tester, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if tt.HasText(u) {
			t.Fatalf("unexpected text %q in %v", u, tt.Texts())
		}
	}
}

func assertRectAlignedX(t *testing.T, label string, a, b ui.Rect) {
	t.Helper()
	if a.X != b.X || a.W != b.W {
		t.Fatalf("%s misaligned: a=%+v b=%+v", label, a, b)
	}
}

func countText(tt *ui.Tester, target string) int {
	n := 0
	for _, txt := range tt.Texts() {
		if txt == target {
			n++
		}
	}
	return n
}

func almostEq(a, b, tol float32) bool {
	return float32(math.Abs(float64(a-b))) <= tol
}

func renderContentWithHeader(s *viewState, width, height int, headerHeight *float32) *ui.Tester {
	return testUI(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		*headerHeight = sidebar.HeaderHeight(c)
		ui.Box(c).Fill().Children(func() {
			s.contentView(c)
			ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
				AlignItems(ui.Center).Padding(6, 16, 6, 16).Children(func() {
				s.shellContentTitle(c, nil)
			})
		})
	}, width, height)
}

func sweepLauncherBaseState() *viewState {
	s := readyState("benchmarks")
	s.engine, s.model = "llama.cpp", "tiny.gguf"
	s.speed = &speedWorkspace{sweep: true}
	s.progress = &inferyard.WorkspaceProgress{
		NextAction: "prepare_candidate",
		Bundles:    []inferyard.BundleProgress{{Bundle: core.SweepBundle}, {Bundle: "zh-svg-pelican"}},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines:   map[string]core.EngineEligibility{"llama.cpp": {State: core.EngineCheckEligible}},
	}
	s.registry = core.Registry{
		Engines: []core.EngineAsset{
			{Name: "llama.cpp", Family: "llama-cpp", Path: "/engines/llama-server"},
			{Name: "vLLM", Family: "vllm", Path: "/engines/vllm"},
			{Name: "PolyStrata", Family: "polystrata", Kind: "local_installation"},
		},
		Models: []core.ModelAsset{
			{Name: "tiny.gguf", Format: "gguf", Available: true, SizeBytes: ptr(int64(4 << 30)), ContextLength: ptr(int64(32768)), Path: "/models/tiny.gguf"},
		},
	}
	s.recentServices = []core.ServicePreset{{PresetName: "daily", Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 8192, ExtraArgs: []string{"-ctk", "f16", "--keep"}}}
	return s
}

func sweepLauncherState() *viewState {
	s := sweepLauncherBaseState()
	s.sweepState().mode = sweepModeParams
	return s
}

func sweepResultFixture() core.SweepRecord {
	tps := 42.5
	return core.SweepRecord{
		SchemaVersion: 1, ID: "abcdef1234567890", NodeID: core.LocalNodeID, State: core.SweepStateCompleted,
		CreatedAt: "2026-11-30T10:00:00Z", UpdatedAt: "2026-11-30T10:04:30Z",
		Family: "llama-cpp", Bundle: core.SweepBundle, ReasoningMode: core.ReasoningModeOff, SpeedFloorTPS: 20,
		Base: core.StandaloneStartRequest{Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 8192},
		Axes: []core.SweepAxis{
			{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}},
			{Field: core.RunParamKVCacheType, Values: []string{"f16", "q8_0"}},
		},
		Hardware: core.SweepHardware{
			Hardware:   json.RawMessage(`{"cpu_model":"Intel i9","logical_cpus":16,"memory_total_bytes":38654705664,"apple_silicon":false,"gpu":{"devices":[{"name":"Intel UHD","memory_total_bytes":2147483648},{"name":"RTX 4090","memory_total_bytes":25769803776}]}}`),
			CapturedAt: "2026-11-30T10:00:00Z", OS: "darwin", Arch: "arm64", EngineVersion: "b5123",
		},
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:  0,
					Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "q8_0"},
					Request: core.StandaloneStartRequest{
						Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 16384,
						GPULayers: ptr(-1), Threads: ptr(8),
						ExtraArgs: []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
					},
					Status: core.SweepItemDone,
				},
				Command:     []string{"/engines/llama-server", "-m", "/models/tiny.gguf", "--alias", "qwen[8b]", "-c", "16384"},
				ReportPath:  "/ws/reports/rep-0/studio.json",
				Exclusivity: core.ExclusivityExternal,
				FinishedAt:  "2026-11-30T10:04:00Z",
				Metrics: &core.ReportCompareMetrics{
					Passed: ptr(int64(108)), Valid: ptr(int64(120)), Rate: ptr(0.90), QualityComplete: ptr(true),
					OutputTokensPerSecond: &tps, DecodeTokensPerSecond: &tps, PeakMemoryBytes: ptr(float64(6 << 30)),
				},
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index: 1, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "q8_0"},
					Status: core.SweepItemExcluded, Reason: core.SweepExcludeMemoryExceeded,
					EstimatedGB: ptr(12.4), AvailableGB: ptr(8.0),
				},
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index: 2, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "f16"},
					Status: core.SweepItemFailed,
				},
				Error:   &core.ApiError{Code: "engine_start_failed", Message: "OOM"},
				LogTail: []string{"alloc failed", "exit 1"},
			},
		},
	}
}

func reportFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/studio.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func reportFixtureService(t *testing.T) (*core.Service, string) {
	t.Helper()
	noCLI := filepath.Join(t.TempDir(), "no-cli")
	svc, root := newTestService(t, core.UserSettings{InferyardPath: &noCLI}, func(context.Context, string, ...string) (inferyard.Execution, error) {
		panic("reading a report must not run CLI commands")
	})
	dir := filepath.Join(root, "reports", "summary-1")
	writeTestFile(t, filepath.Join(dir, "studio.json"), reportFixture(t))
	return svc, dir
}

func coreReportFromFixture(t *testing.T) (core.ReportIndex, error) {
	t.Helper()
	svc, _ := reportFixtureService(t)
	idx, apiErr := svc.ReportIndex("summary-1")
	if apiErr != nil {
		t.Fatalf("ReportIndex failed: %v", apiErr)
	}
	return *idx, nil
}
