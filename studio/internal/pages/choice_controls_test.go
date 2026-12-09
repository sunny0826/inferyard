package pages

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestChoiceControlsSwitchVsCheckboxSemantics(t *testing.T) {
	s := newRegistryState("services", []core.EngineAsset{{Name: "llama.cpp", Family: "llama-cpp"}}, []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Format: "gguf", Available: true}})
	s.serviceParams.open, s.serviceParams.mode, s.serviceParams.engine, s.serviceParams.model = true, serviceParamsModeNew, "llama.cpp", "Qwen3-8B-Q4_K_M.gguf"
	tt := ui.NewTester(func(c *ui.Context) { s.serviceParamsDrawer(c) }, 960, 1200)
	tt.Frame()
	settleMotion(tt)
	requireRole(t, tt, ui.RoleCheckBox, l10n.TR("services.params.lan_label"))
	requireNoRole(t, tt, ui.RoleSwitch, l10n.TR("services.params.lan_label"))
	requireRole(t, tt, ui.RoleCheckBox, l10n.TR("common.flash_attn"))

	sBench := readyState("benchmarks")
	sBench.settings.Settings.ReasoningMode, sBench.settings.Effective.ReasoningMode, sBench.reasoningMode = core.ReasoningModeOff, core.ReasoningModeOff, core.ReasoningModeOff
	ttBench := ui.NewTester(func(c *ui.Context) { ui.Column(c).FillWidth().Children(func() { sBench.reasoningModeView(c) }) }, 640, 200)
	ttBench.Frame()
	thinkLabel := l10n.TR("dashboard.candidate.reasoning_mode_switch")
	requireRole(t, ttBench, ui.RoleCheckBox, thinkLabel)
	click(t, ttBench, thinkLabel)
	if sBench.reasoningMode != core.ReasoningModeOn || sBench.settings.Settings.ReasoningMode != core.ReasoningModeOff {
		t.Fatalf("form checkbox mutated wrong state: run=%q saved=%q", sBench.reasoningMode, sBench.settings.Settings.ReasoningMode)
	}

	sSet := readyState("settings")
	sSet.trayUnavailable = true
	ttSet := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() { sSet.reasoningModeSettingRow(c); sSet.traySettingRows(c) })
	}, 720, 320)
	ttSet.Frame()
	requireRole(t, ttSet, ui.RoleSwitch, thinkLabel)
	if traySw := requireRole(t, ttSet, ui.RoleSwitch, l10n.TR("settings.tray.switch_label")); !traySw.Disabled {
		t.Fatalf("expected Minimize to Tray switch disabled when trayUnavailable=true: %+v", traySw)
	}
}

func TestChoiceControlsRadioGroupsAndWorkspaceSettingsUnchecked(t *testing.T) {
	s := readyState("settings")
	s.accentMode = "cobalt"
	ttAccent := ui.NewTester(func(c *ui.Context) { s.accentColorRow(c) }, 640, 120)
	ttAccent.Frame()
	requireRole(t, ttAccent, ui.RoleRadioGroup, l10n.TR("settings.appearance.accent_label"))
	if cobalt := requireRole(t, ttAccent, ui.RoleRadio, l10n.TR("settings.appearance.accent.cobalt")); !cobalt.Checked {
		t.Fatalf("expected cobalt swatch checked: %+v", cobalt)
	}

	ttWS := ui.NewTester(func(c *ui.Context) { ui.Box(c).Width(220).Children(func() { s.workspaceModeSwitcher(c) }) }, 260, 80)
	ttWS.Frame()
	inf := requireRole(t, ttWS, ui.RoleRadio, l10n.TR("workspace.inference.aria"))
	bench := requireRole(t, ttWS, ui.RoleRadio, l10n.TR("workspace.benchmark.aria"))
	if inf.Checked || bench.Checked {
		t.Fatalf("neither workspace radio should be checked on Settings: inf=%v bench=%v", inf.Checked, bench.Checked)
	}

	sShare := readyState("reports")
	sShare.shareCard = &shareCardDialogState{
		open: true,
		spec: shareCardSpec{Title: "Demo", AllowedTemplates: []shareCardTemplate{shareTemplateQwenGrid, shareTemplateLeaderboard}},
		opts: shareCardOptions{Template: shareTemplateQwenGrid, Ratio: shareRatioLandscape, ThemeMode: core.ThemeSystem},
	}
	ttShare := ui.NewTester(func(c *ui.Context) { sShare.shareCardDialog(c) }, 960, 720)
	ttShare.Frame()
	settleMotion(ttShare)
	requireRole(t, ttShare, ui.RoleRadioGroup, l10n.TR("share_card.field.template"))
	if tpl := requireRole(t, ttShare, ui.RoleRadio, l10n.TR("share_card.template.qwen_grid")); !tpl.Checked {
		t.Fatalf("expected active chart style radio checked: %+v", tpl)
	}
}

func TestChoiceControlsShortSegmentedLongSelectAndCustomProfile(t *testing.T) {
	s := readyState("settings")
	s.fontSizeMode = core.FontSizeDefault
	ttFont := ui.NewTester(func(c *ui.Context) { s.fontSizeRow(c) }, 720, 100)
	ttFont.Frame()
	requireRole(t, ttFont, ui.RoleRadioGroup, l10n.TR("settings.appearance.font_size_label"))

	sEng := readyState("engines")
	ttWiz := ui.NewTester(func(c *ui.Context) { sEng.localEngineWizardView(c) }, 720, 600)
	ttWiz.Frame()
	requireRole(t, ttWiz, ui.RolePopUpButton, l10n.TR("engine.wizard.family_label"))

	stDL := &downloadsUIState{selectedRelease: map[string]string{}, selectedPlatform: map[string]string{}, selectedBuild: map[string]string{}}
	fam := core.EngineFamilyCatalog{
		ID: "ninfer", Name: "NInfer",
		Releases: []core.EngineRelease{
			{ID: "r1", Version: "1.0", Channel: "stable", Distribution: "official", Builds: []core.EnginePlatformBuild{
				{ID: "b1", Platform: "windows-x64", Variant: "CUDA 13.2 · RTX 40 (sm_89)"},
				{ID: "b2", Platform: "windows-x64", Variant: "CUDA 13.2 · RTX 50 (sm_120)"},
			}},
			{ID: "r2", Version: "1.1-rc", Channel: "snapshot", Distribution: "official", Builds: []core.EnginePlatformBuild{{ID: "b3", Platform: "windows-x64", Variant: "CUDA 13.2"}}},
		},
	}
	ttEng := ui.NewTester(func(c *ui.Context) {
		sEng.engineDrawerConfigSection(c, stDL, engineDrawerConfigSpec{
			family: fam, releases: fam.Releases, rel: fam.Releases[0], platforms: []string{"windows-x64"},
			activePlatform: "windows-x64", builds: fam.Releases[0].Builds, build: fam.Releases[0].Builds[0],
			hostPlatform: "windows-x64", showStableToggle: true,
		})
	}, 580, 600)
	ttEng.Frame()
	requireRole(t, ttEng, ui.RoleSwitch, l10n.TR("downloads.engine_drawer.stable_only"))
	requireRole(t, ttEng, ui.RolePopUpButton, l10n.TR("downloads.engine_drawer.select_variant"))

	selected := "opt-1"
	opts := []components.NativeSelectOption[string]{
		{Value: "opt-1", Label: "Alpha Model"}, {Value: "opt-2", Label: "Beta Model"}, {Value: "opt-3", Label: "Gamma Model"},
		{Value: "opt-4", Label: "Delta Model"}, {Value: "opt-5", Label: "Epsilon Model"}, {Value: "opt-6", Label: "Zeta Model"},
	}
	ttSel := ui.NewTester(func(c *ui.Context) {
		studioSelectField(c, studioSelectFieldSpec[string]{Key: "test-long-select", Name: "Pick Model", Selected: &selected, Options: opts})
	}, 500, 480)
	ttSel.Frame()
	click(t, ttSel, "Pick Model")
	requireRole(t, ttSel, ui.RoleTextField, "Pick Model · "+l10n.TR("common.select.search_placeholder"))
	ttSel.Type("zzzz-none")
	ttSel.Frame()
	requireTexts(t, ttSel, l10n.TRf("common.select.no_match", "query", "zzzz-none"))

	sCustom := readyState("services")
	sCustom.registry.Engines = []core.EngineAsset{{Name: "llama.cpp", Family: "llama-cpp"}}
	sCustom.registry.Models = []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Format: "gguf", Available: true}}
	sCustom.serviceParams.open, sCustom.serviceParams.mode, sCustom.serviceParams.engine, sCustom.serviceParams.model, sCustom.serviceParams.tier = true, serviceParamsModeNew, "llama.cpp", "Qwen3-8B-Q4_K_M.gguf", serviceParamsTierCustom
	ttCust := ui.NewTester(func(c *ui.Context) { sCustom.serviceParamsDrawer(c) }, 960, 1200)
	ttCust.Frame()
	settleMotion(ttCust)
	requireNoRole(t, ttCust, ui.RoleRadio, l10n.TR("common.custom"))
	for _, key := range []string{"services.params.tier.balanced", "services.params.tier.memory", "services.params.tier.throughput"} {
		if r := requireRole(t, ttCust, ui.RoleRadio, l10n.TR(key)); r.Checked {
			t.Fatalf("expected %q unchecked while tier is custom", key)
		}
	}
}

func TestMotionCurvesAndEntranceTransitions(t *testing.T) {
	if peak, _ := bezierPeak(0.2, 1.45, 0.35); math.Abs((peak-1)*100-6.6) > 0.3 {
		t.Fatalf("menu curve overshoot = %.2f%%, want ~6.6%%", (peak-1)*100)
	}
	k, c := springFromRatio(0.68, 180*time.Millisecond)
	if p, _ := springPeak(k, c); p < 1.04 || p > 1.065 {
		t.Fatalf("panel spring overshoot = %.3f, want ~5%%", p-1)
	}
	if v := (ui.SpringOptions{Stiffness: k, Damping: c}).Progress(180 * time.Millisecond); math.Abs(v-1) > 0.01 {
		t.Fatalf("panel spring at 180ms = %.3f, want 1", v)
	}
	if p, _ := springPeak(600, 26); (1-0.78)*(p-1) < 0.02 || (1-0.78)*(p-1) > 0.04 {
		t.Fatalf("preview size overshoot = %.3f, want ~3%%", (1-0.78)*(p-1))
	}
	if bounceForWidth(1.45, 600) >= 1.45 || bounceForWidth(1.45, 200) != 1.45 {
		t.Fatal("larger surfaces must bounce less, small ones fully")
	}

	scene := func(open *bool) func(*ui.Context) {
		return func(c *ui.Context) {
			ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if !*open {
					return
				}
				el := ui.Box(c.Key("motion-box")).Size(200, 100).Label("motion-box").
					Transition(exitTransition(c, motionMenu, ui.Motion{Opacity: 0, Scale: 0.96}))
				entrance{Kind: motionMenu, Y: -6, SX: 0.96, SY: 0.86, Move: motionMenu.Curve(c, 360*time.Millisecond, motionBounceEase(1.45))}.Play(c, el)
			})
		}
	}

	open := true
	tt := ui.NewTester(scene(&open), 400, 300)
	tt.Frame()
	if start := requireFind(t, tt, "motion-box"); start.H >= 100 || start.W >= 200 || start.H/100 >= start.W/200 {
		t.Fatalf("entrance must start squashed: %+v", start)
	}
	tt.Advance(time.Second)
	if end := requireFind(t, tt, "motion-box"); end.W != 200 || end.H != 100 || end.X != 100 || end.Y != 100 {
		t.Fatalf("entrance must land in place: %+v", end)
	}

	open2 := true
	ttRapid := ui.NewTester(scene(&open2), 400, 300)
	ttRapid.Frame()
	for range 6 {
		ttRapid.Advance(40 * time.Millisecond)
		open2 = !open2
		ttRapid.Frame()
	}
	open2 = true
	ttRapid.Frame()
	ttRapid.Advance(2 * time.Second)
	if r := requireFind(t, ttRapid, "motion-box"); r.W != 200 || r.H != 100 || r.X != 100 || r.Y != 100 {
		t.Fatalf("after rapid toggling box must rest in place: %+v", r)
	}
	open2 = false
	ttRapid.Frame()
	ttRapid.Advance(2 * time.Second)
	if _, ok := ttRapid.Find("motion-box"); ok {
		t.Fatal("closed box must be gone after exit ends")
	}

	open3 := true
	ttRM := ui.NewTester(scene(&open3), 400, 300)
	ttRM.SetPreferences(ui.Preferences{ReduceMotion: true})
	ttRM.Frame()
	if r := requireFind(t, ttRM, "motion-box"); r.W != 200 || r.H != 100 || r.X != 100 || r.Y != 100 {
		t.Fatalf("reduced motion must not move or squash: %+v", r)
	}
}
