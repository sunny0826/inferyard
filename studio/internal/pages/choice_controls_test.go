package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestChoiceControlsSwitchVsCheckboxSemantics(t *testing.T) {
	s := readyState("services")
	s.serviceParams.open = true
	s.serviceParams.mode = serviceParamsModeNew
	s.serviceParams.engine = "llama.cpp"
	s.serviceParams.model = "Qwen3-8B-Q4_K_M.gguf"
	s.registry.Engines = []core.EngineAsset{{Name: "llama.cpp", Family: "llama-cpp"}}
	s.registry.Models = []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Format: "gguf", Available: true}}

	tt := ui.NewTester(func(c *ui.Context) {
		s.serviceParamsDrawer(c)
	}, 960, 1200)
	tt.Frame()
	settleMotion(tt)

	if _, ok := tt.AccessByRole(ui.RoleCheckBox, l10n.TR("services.params.lan_label")); !ok {
		t.Fatal("expected LAN access in submit form to use RoleCheckBox")
	}
	if _, ok := tt.AccessByRole(ui.RoleSwitch, l10n.TR("services.params.lan_switch_label")); ok {
		t.Fatal("LAN access inside submit form must not use RoleSwitch")
	}
	if _, ok := tt.AccessByRole(ui.RoleCheckBox, l10n.TR("services.params.flash_attn_label")); !ok {
		t.Fatal("expected Flash Attention in submit form to use RoleCheckBox")
	}

	// Benchmark form Thinking Mode is a Checkbox (per-run) while Settings exposes a Switch (auto-save).
	sBench := readyState("benchmarks")
	sBench.settings.Settings.ReasoningMode = core.ReasoningModeOff
	sBench.settings.Effective.ReasoningMode = core.ReasoningModeOff
	sBench.reasoningMode = core.ReasoningModeOff
	ttBench := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			sBench.reasoningModeView(c)
		})
	}, 640, 200)
	ttBench.Frame()
	thinkLabel := l10n.TR("dashboard.candidate.reasoning_mode_switch")
	if _, ok := ttBench.AccessByRole(ui.RoleCheckBox, thinkLabel); !ok {
		t.Fatal("expected Thinking Mode in benchmark form to use RoleCheckBox")
	}
	if err := ttBench.Click(thinkLabel); err != nil {
		t.Fatalf("Click thinking checkbox: %v", err)
	}
	if sBench.reasoningMode != core.ReasoningModeOn {
		t.Fatalf("expected per-run reasoningMode=on after check, got %q", sBench.reasoningMode)
	}
	if sBench.settings.Settings.ReasoningMode != core.ReasoningModeOff {
		t.Fatalf("checking form checkbox must not mutate saved global settings immediately, got %q", sBench.settings.Settings.ReasoningMode)
	}

	sSet := readyState("settings")
	sSet.trayUnavailable = true
	ttSet := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			sSet.reasoningModeSettingRow(c)
			sSet.traySettingRows(c)
		})
	}, 720, 320)
	ttSet.Frame()
	if _, ok := ttSet.AccessByRole(ui.RoleSwitch, l10n.TR("dashboard.candidate.reasoning_mode_switch")); !ok {
		t.Fatal("expected global Thinking Mode in Settings to use RoleSwitch")
	}
	traySw, ok := ttSet.AccessByRole(ui.RoleSwitch, l10n.TR("settings.tray.switch_label"))
	if !ok || !traySw.Disabled {
		t.Fatalf("expected Minimize to Tray switch disabled when trayUnavailable=true, got ok=%v node=%+v", ok, traySw)
	}
}

func TestChoiceControlsRadioGroupsAndWorkspaceSettingsUnchecked(t *testing.T) {
	// Accent color swatches must expose RoleRadioGroup + RoleRadio with Checked state.
	s := readyState("settings")
	s.accentMode = "cobalt"
	ttAccent := ui.NewTester(func(c *ui.Context) {
		s.accentColorRow(c)
	}, 640, 120)
	ttAccent.Frame()
	if _, ok := ttAccent.AccessByRole(ui.RoleRadioGroup, l10n.TR("settings.appearance.accent_label")); !ok {
		t.Fatal("expected Accent Color swatches to be a RoleRadioGroup")
	}
	cobalt, ok := ttAccent.AccessByRole(ui.RoleRadio, l10n.TR("settings.appearance.accent.cobalt"))
	if !ok || !cobalt.Checked {
		t.Fatalf("expected cobalt swatch as checked RoleRadio, got ok=%v node=%+v", ok, cobalt)
	}

	// Workspace switcher on Settings must not mark either workspace radio as ARIA-checked.
	ttWS := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(220).Children(func() {
			s.workspaceModeSwitcher(c)
		})
	}, 260, 80)
	ttWS.Frame()
	inf, ok1 := ttWS.AccessByRole(ui.RoleRadio, l10n.TR("workspace.inference.aria"))
	bench, ok2 := ttWS.AccessByRole(ui.RoleRadio, l10n.TR("workspace.benchmark.aria"))
	if !ok1 || !ok2 {
		t.Fatalf("expected workspace radios: inf=%v bench=%v", ok1, ok2)
	}
	if inf.Checked || bench.Checked {
		t.Fatalf("expected neither workspace radio checked on Settings page: inf=%v bench=%v", inf.Checked, bench.Checked)
	}

	// Share Card Chart Style must expose RoleRadioGroup + RoleRadio.
	sShare := readyState("reports")
	sShare.shareCard = &shareCardDialogState{
		open: true,
		spec: shareCardSpec{
			Title:            "Demo",
			AllowedTemplates: []shareCardTemplate{shareTemplateQwenGrid, shareTemplateLeaderboard},
		},
		opts: shareCardOptions{
			Template:  shareTemplateQwenGrid,
			Ratio:     shareRatioLandscape,
			ThemeMode: core.ThemeSystem,
		},
	}
	ttShare := ui.NewTester(func(c *ui.Context) {
		sShare.shareCardDialog(c)
	}, 960, 720)
	ttShare.Frame()
	settleMotion(ttShare)
	if _, ok := ttShare.AccessByRole(ui.RoleRadioGroup, l10n.TR("share_card.field.template")); !ok {
		t.Fatal("expected Share Card Chart Style to expose RoleRadioGroup")
	}
	tplRadio, ok := ttShare.AccessByRole(ui.RoleRadio, l10n.TR("share_card.template.qwen_grid"))
	if !ok || !tplRadio.Checked {
		t.Fatalf("expected active chart style radio checked, got ok=%v node=%+v", ok, tplRadio)
	}
}

func TestChoiceControlsShortSegmentedAndLongSearchableSelect(t *testing.T) {
	// Font size (5 short options) uses RoleRadioGroup / RoleRadio.
	s := readyState("settings")
	s.fontSizeMode = core.FontSizeDefault
	ttFont := ui.NewTester(func(c *ui.Context) {
		s.fontSizeRow(c)
	}, 720, 100)
	ttFont.Frame()
	if _, ok := ttFont.AccessByRole(ui.RoleRadioGroup, l10n.TR("settings.appearance.font_size_label")); !ok {
		t.Fatal("expected Settings Font Size to use segmented RoleRadioGroup")
	}

	// Local engine wizard family (6 options) uses RolePopUpButton, not RoleRadioGroup.
	sEng := readyState("engines")
	ttWiz := ui.NewTester(func(c *ui.Context) {
		sEng.localEngineWizardView(c)
	}, 720, 600)
	ttWiz.Frame()
	if _, ok := ttWiz.AccessByRole(ui.RolePopUpButton, l10n.TR("engine.wizard.family_label")); !ok {
		t.Fatal("expected 6-option Engine Family picker to use RolePopUpButton select")
	}

	// Engine detail drawer: Stable only is RoleSwitch and Variant is RolePopUpButton (not overflowing segmented).
	stDL := &downloadsUIState{
		selectedRelease:  map[string]string{},
		selectedPlatform: map[string]string{},
		selectedBuild:    map[string]string{},
	}
	fam := core.EngineFamilyCatalog{
		ID:   "ninfer",
		Name: "NInfer",
		Releases: []core.EngineRelease{
			{
				ID: "r1", Version: "1.0", Channel: "stable", Distribution: "official",
				Builds: []core.EnginePlatformBuild{
					{ID: "b1", Platform: "windows-x64", Variant: "CUDA 13.2 · RTX 40 (sm_89)"},
					{ID: "b2", Platform: "windows-x64", Variant: "CUDA 13.2 · RTX 50 (sm_120)"},
				},
			},
			{
				ID: "r2", Version: "1.1-rc", Channel: "snapshot", Distribution: "official",
				Builds: []core.EnginePlatformBuild{{ID: "b3", Platform: "windows-x64", Variant: "CUDA 13.2"}},
			},
		},
	}
	ttEng := ui.NewTester(func(c *ui.Context) {
		sEng.engineDrawerConfigSection(c, stDL, fam, fam.Releases, fam.Releases[0], []string{"windows-x64"}, "windows-x64", fam.Releases[0].Builds, fam.Releases[0].Builds[0], "windows-x64", true)
	}, 580, 600)
	ttEng.Frame()
	if _, ok := ttEng.AccessByRole(ui.RoleSwitch, l10n.TR("downloads.engine_drawer.stable_only")); !ok {
		t.Fatal("expected Stable only immediate filter in Engine drawer to use RoleSwitch")
	}
	if _, ok := ttEng.AccessByRole(ui.RolePopUpButton, l10n.TR("downloads.engine_drawer.select_variant")); !ok {
		t.Fatal("expected dynamic Build Variant picker in Engine drawer to use RolePopUpButton select")
	}

	// Searchable studioSelectField (>= 6 options) shows search box and empty match message.
	selected := "opt-1"
	opts := []components.NativeSelectOption[string]{
		{Value: "opt-1", Label: "Alpha Model"},
		{Value: "opt-2", Label: "Beta Model"},
		{Value: "opt-3", Label: "Gamma Model"},
		{Value: "opt-4", Label: "Delta Model"},
		{Value: "opt-5", Label: "Epsilon Model"},
		{Value: "opt-6", Label: "Zeta Model"},
	}
	ttSel := ui.NewTester(func(c *ui.Context) {
		studioSelectField(c, "test-long-select", "Pick Model", "", &selected, opts, false)
	}, 500, 480)
	ttSel.Frame()
	if err := ttSel.Click("Pick Model"); err != nil {
		t.Fatalf("open long select: %v", err)
	}
	searchLabel := "Pick Model · " + l10n.TR("common.select.search_placeholder")
	if _, ok := ttSel.AccessByRole(ui.RoleTextField, searchLabel); !ok {
		t.Fatalf("expected search field %q in 6-option select popup", searchLabel)
	}
	ttSel.Type("zzzz-none")
	ttSel.Frame()
	wantEmpty := l10n.TRf("common.select.no_match", "query", "zzzz-none")
	if !ttSel.HasText(wantEmpty) {
		t.Fatalf("expected empty-match text %q, got %v", wantEmpty, ttSel.Texts())
	}
}

func TestChoiceControlsTuningProfileCustomNoDisabledSegment(t *testing.T) {
	s := readyState("services")
	s.serviceParams.open = true
	s.serviceParams.mode = serviceParamsModeNew
	s.serviceParams.engine = "llama.cpp"
	s.serviceParams.model = "Qwen3-8B-Q4_K_M.gguf"
	s.serviceParams.tier = serviceParamsTierCustom
	s.registry.Engines = []core.EngineAsset{{Name: "llama.cpp", Family: "llama-cpp"}}
	s.registry.Models = []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Format: "gguf", Available: true}}

	tt := ui.NewTester(func(c *ui.Context) {
		s.serviceParamsDrawer(c)
	}, 960, 1200)
	tt.Frame()
	settleMotion(tt)

	if _, ok := tt.AccessByRole(ui.RoleRadio, l10n.TR("services.params.tier.custom")); ok {
		t.Fatal("Custom should be shown as a badge, not an unclickable disabled RoleRadio segment")
	}
	for _, key := range []string{"services.params.tier.balanced", "services.params.tier.memory", "services.params.tier.throughput"} {
		r, ok := tt.AccessByRole(ui.RoleRadio, l10n.TR(key))
		if !ok {
			t.Fatalf("missing tuning profile radio %q", key)
		}
		if r.Checked {
			t.Fatalf("expected %q unchecked while tier is custom", key)
		}
	}
}
