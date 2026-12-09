package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestResolveBrandIcons(t *testing.T) {
	type iconCase struct {
		in         string
		want       *ui.SVG
		monochrome bool
	}
	check := func(name string, fn func(string) (*ui.SVG, bool), cases []iconCase) {
		t.Helper()
		for _, tc := range cases {
			if got, mono := fn(tc.in); got != tc.want || mono != tc.monochrome {
				t.Errorf("%s(%q) = (%v, %v), want (%v, %v)", name, tc.in, got, mono, tc.want, tc.monochrome)
			}
		}
	}
	check("resolveBrandOSIcon", resolveBrandOSIcon, []iconCase{
		{"darwin", svgBrandApple, true}, {"macOS arm64", svgBrandApple, true},
		{"windows", svgBrandWindows, false}, {"windows/amd64", svgBrandWindows, false},
		{"linux", svgBrandLinux, true}, {"linux/amd64", svgBrandLinux, true},
		{"omarchy", svgBrandLinux, true}, {"unknown", nil, false},
	})
	check("resolveBrandHardwareIcon", resolveBrandHardwareIcon, []iconCase{
		{"NVIDIA GeForce RTX 4090", svgBrandNvidia, false}, {"RTX 5090", svgBrandNvidia, false},
		{"Apple M4 Max", svgBrandApple, true}, {"M2 Ultra", svgBrandApple, true},
		{"AMD Ryzen 9 7950X", svgBrandAMD, true}, {"AMD Radeon RX 7900 XTX", svgBrandAMD, true},
		{"Intel(R) Core(TM) i9-14900K", svgBrandIntel, false}, {"Intel Arc A770", svgBrandIntel, false},
		{"Vulkan GPU", svgBrandVulkan, false}, {"Generic CPU", nil, false},
	})
	check("resolveBrandBackendIcon", resolveBrandBackendIcon, []iconCase{
		{"cuda", svgBrandNvidia, false}, {"metal", svgBrandApple, true},
		{"hip", svgBrandAMD, true}, {"rocm", svgBrandAMD, true},
		{"sycl", svgBrandIntel, false}, {"vulkan", svgBrandVulkan, false}, {"cpu", nil, false},
	})
	for _, tc := range []struct {
		name  string
		want  *ui.SVG
		color bool
	}{
		{"oMLX", svgBrandOMLX, false},
		{"omlx · 0.8.5", svgBrandOMLX, false},
		{"mlx-lm", svgBrandMLX, false},
		{"LM Studio", nil, false},
		{"lmstudio", nil, false},
	} {
		if got, color := resolveBrandEngineIcon(tc.name, false); got != tc.want || color != tc.color {
			t.Errorf("resolveBrandEngineIcon(%q) = (%v, %v), want (%v, %v)", tc.name, got, color, tc.want, tc.color)
		}
	}
	if engineIconKind("oMLX · 0.8.5") != stateActive || engineIconKind("mlx-lm") != stateActive {
		t.Fatal("expected oMLX and mlx-lm to use stateActive icon kind")
	}
	if unsupported := svgBrandOMLX.Unsupported(); len(unsupported) > 0 {
		t.Fatalf("svgBrandOMLX has unsupported SVG features: %v", unsupported)
	}
	if w, h := svgBrandOMLX.Size(); w != 160 || h != 160 {
		t.Fatalf("svgBrandOMLX.Size() = (%v, %v), want (160, 160)", w, h)
	}
}

func TestDistinctNodeGPUHintSkipsDuplicateOSBrand(t *testing.T) {
	for _, tc := range []struct {
		os, platform, hw string
		wantEmpty        bool
	}{
		{"darwin", "darwin/arm64", "Apple M4 · 16GB RAM", true},
		{"linux", "linux/amd64", "NVIDIA GeForce MX550 2GB · 39GB RAM", false},
		{"darwin", "darwin/amd64", "AMD Radeon Pro 5500M · 32GB RAM", false},
	} {
		n := core.NodeSnapshot{Record: core.NodeRecord{OS: tc.os, Platform: tc.platform, HardwareSummary: tc.hw}}
		if got := distinctNodeGPUHint(n, tc.hw); (got == "") != tc.wantEmpty {
			t.Fatalf("distinctNodeGPUHint(%s, %q) = %q, wantEmpty=%v", tc.platform, tc.hw, got, tc.wantEmpty)
		}
	}
}

func TestRichAndDisabledSelectAccessibilityRoles(t *testing.T) {
	s := newRegistryState("benchmarks", []core.EngineAsset{{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Backend: "metal"}}, nil)
	selectedEngine := ""
	tt := testUI(func(c *ui.Context) {
		options, _, _ := s.engineChoices(c)
		ui.Column(c).Fill().Padding(16).Children(func() {
			s.engineSelectField(c, "test-engine-select", "引擎", "", &selectedEngine, options)
			disabledSelectField(c, "测评模型", "", "请先选择引擎")
		})
	}, 640, 480)
	tt.Frame()

	if engBtn := requireRole(t, tt, ui.RolePopUpButton, "引擎"); engBtn.Disabled {
		t.Fatalf("expected enabled RolePopUpButton for 引擎, got %+v", engBtn)
	}
	if modBtn := requireRole(t, tt, ui.RolePopUpButton, "测评模型"); !modBtn.Disabled || modBtn.Value != "请先选择引擎" {
		t.Fatalf("expected disabled RolePopUpButton for 测评模型, got %+v", modBtn)
	}
	requireNoRole(t, tt, ui.RoleMenuButton, "测评模型")

	click(t, tt, "引擎")
	requireRole(t, tt, ui.RoleScroll, "引擎")
	wantItem := "[GPU · Metal] mlx-lm · 0.32.2"
	if opt := requireRole(t, tt, ui.RoleOption, wantItem); opt.Disabled {
		t.Fatalf("expected enabled RoleOption %q, got %+v", wantItem, opt)
	}
	requireTexts(t, tt, "mlx-lm · 0.32.2")
	click(t, tt, wantItem)
	if selectedEngine != "mlx-lm · 0.32.2" {
		t.Fatalf("selectedEngine = %q, want mlx-lm · 0.32.2", selectedEngine)
	}
	if engAfter := requireRole(t, tt, ui.RolePopUpButton, "引擎"); engAfter.Value != wantItem {
		t.Fatalf("trigger Value = %q, want %q", engAfter.Value, wantItem)
	}
}

func TestDeviceGPUVRAMSharedHostMemoryOmitsUnknownPrefix(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(locale))
			wantShared := l10n.TR("device.label.shared_host_memory")
			wantMissing := l10n.TR("common.unknown")
			wantUnmeasured := wantMissing + " — " + l10n.TR("device.label.not_measured")

			apple := deviceObject{"name": "Apple M4 Pro", "memory_kind": "shared_host", "memory_total_bytes": nil, "missing": map[string]any{"memory_total_bytes": "shared_host_memory"}}
			if got := deviceMeasurement(apple, "memory_total_bytes", true); got != wantShared {
				t.Fatalf("deviceMeasurement(shared_host_memory) = %q, want %q", got, wantShared)
			}
			for _, tc := range []struct {
				name string
				obj  deviceObject
				want string
			}{
				{"apple", apple, wantShared},
				{"preview", deviceObject{"name": "Apple M4 Pro", "missing": map[string]any{"memory_total_bytes": "shared_host_memory"}}, wantShared},
				{"sharedKindOnly", deviceObject{"name": "Apple M4 Pro", "memory_kind": "shared_host"}, wantShared},
				{"unmeasured", deviceObject{"name": "Intel UHD", "memory_kind": "unmeasured", "memory_total_bytes": nil, "missing": map[string]any{"memory_total_bytes": "not_measured"}}, wantUnmeasured},
				{"discrete", deviceObject{"name": "NVIDIA GeForce RTX 4090", "memory_total_bytes": json.Number("25769803776")}, "24.00 GiB"},
			} {
				got := deviceGPUVRAMFor(nil, tc.obj)
				if got != tc.want || (tc.name == "preview" && strings.Contains(got, wantMissing)) {
					t.Fatalf("%s VRAM = %q, want %q", tc.name, got, tc.want)
				}
			}
		})
	}
}

func TestComputeBackendBadgesChoicesAndSpeedPreservation(t *testing.T) {
	if computeBackendStateKind("cuda") != stateInfo || computeBackendStateKind("cpu") != stateWarning {
		t.Fatal("unexpected compute backend state kind")
	}
	if got := computeBackendChoiceLabel("llama-server", "cuda"); got != "[GPU · CUDA] llama-server" {
		t.Fatalf("unexpected choice label: %q", got)
	}
	if got := computeBackendChoiceLabel("[CPU] llama-server", "cpu"); got != "[CPU] llama-server" {
		t.Fatalf("expected idempotent choice label, got %q", got)
	}
	gotBackends := reportSummaryBackends(core.ReportSummary{RunSummaries: []core.ReportListRun{{RunID: "r1", Backend: "cpu"}, {RunID: "r2", Backend: "cuda"}, {RunID: "r3", Backend: "CPU"}}})
	if !slices.Equal(gotBackends, []string{"cpu", "cuda"}) {
		t.Fatalf("unexpected report backends: %v", gotBackends)
	}

	s := newRegistryState("benchmarks", []core.EngineAsset{
		{Name: "llama-cpu", Family: "llama-cpp", Backend: "cpu"},
		{Name: "llama-gpu", Family: "llama-cpp", Backend: "cuda"},
	}, nil)
	opts, _, hasEligible := s.engineChoices(nil)
	if !hasEligible || len(opts) != 3 || opts[1].Label != "[CPU] llama-cpu" || opts[2].Label != "[GPU · CUDA] llama-gpu" {
		t.Fatalf("unexpected engineChoices: hasEligible=%v opts=%+v", hasEligible, opts)
	}

	st := speedFromTask(core.RunTask{
		TaskId: "speed-1", Kind: "context_speed", State: "done", Backend: "cuda",
		ContextSpeed: &core.ContextSpeedTask{Model: "Qwen", Engine: "llama-gpu", Context: 65536, Stage: "done"},
	})
	st.engine = "b12232"
	if st.backend != "cuda" || (&viewState{}).speedTaskBackend(st) != "cuda" {
		t.Fatalf("speedTaskBackend lost cuda: %q", st.backend)
	}
}

func TestLibraryHardwareBadgesNameEachMissingAssetWithItsTab(t *testing.T) {
	keys := func(badges []hardwareBadge) []string {
		out := make([]string, len(badges))
		for i, b := range badges {
			out[i] = b.key
		}
		return out
	}
	empty := libraryHardwareBadges(false, true, taskAssets{})
	if !slices.Equal(keys(empty), []string{"library.hw.missing_engine", "library.hw.missing_model"}) || empty[0].page != "engines" || empty[1].page != "models" || empty[0].kind != stateWarning {
		t.Fatalf("empty node badges = %+v", empty)
	}
	if got := keys(libraryHardwareBadges(false, true, taskAssets{engine: true})); !slices.Equal(got, []string{"library.hw.missing_model"}) {
		t.Fatalf("engine-only badges = %v", got)
	}
	if ready := libraryHardwareBadges(false, true, taskAssets{engine: true, model: true}); len(ready) != 1 || ready[0].key != "library.hw.ready" || ready[0].action != "" || ready[0].kind != stateSuccess {
		t.Fatalf("ready badges = %+v", ready)
	}
	if got := libraryHardwareBadges(false, false, taskAssets{}); len(got) != 0 {
		t.Fatalf("unscanned node must not claim missing assets: %+v", got)
	}
	if got := keys(libraryHardwareBadges(true, true, taskAssets{})); !slices.Equal(got, []string{"nodes.lib.hw_cached"}) {
		t.Fatalf("offline badges = %v", got)
	}
}
