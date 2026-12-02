//go:build ui_debug && !release

package pages

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func previewSceneZhLabel(labelKey string) string {
	return l10n.T(l10n.LanguageZhHans, labelKey)
}

func isolatePreviewHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	return home
}

func assertPreviewHomeClean(t *testing.T, home string) {
	t.Helper()
	var mygoFontCache string
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		mygoFontCache = filepath.Join(cacheDir, "mygo", "fonts")
	}
	var files []string
	if err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if mygoFontCache != "" && path == mygoFontCache {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("preview mode wrote real files: %v", files)
	}
}

func previewTester(p *previewSession, width, height int) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		c.SetTheme(p.themeFor(c))
		opts := p.shellOptions()
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(205).Shrink(0).FillHeight().Children(func() {
				p.left(c)
				if opts.LeftHeader != nil {
					ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
						AlignItems(ui.Center).Padding(6, 8, 6, 16).Children(func() {
						ui.Spacer(c)
						opts.LeftHeader(c)
					})
				}
			})
			ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
				p.content(c)
				if opts.ContentTitle != nil {
					ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
						AlignItems(ui.Center).Padding(6, 16, 6, 16).Children(func() {
						opts.ContentTitle(c)
					})
				}
			})
		})
	}, width, height)
}

func previewSceneIndex(t *testing.T, label string) int {
	t.Helper()
	for i, scene := range previewScenes {
		if previewSceneZhLabel(scene.labelKey) == label {
			return i
		}
	}
	t.Fatal("unknown scene", label)
	return -1
}

func TestPreviewOutOfBandActionsStayInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, "测评 · 待运行"))
	s := p.state
	s.work(func() (string, *core.ApiError) { t.Fatal("preview executed closure"); return "", nil })
	s.startEngine()
	s.executeBinding("unused", nil)
	s.bindDiscovered(42, "http://127.0.0.1:48857")
	s.retryBenchmark()
	s.refresh(true)
	s.refreshAction()
	p.advance(20 * time.Second)
	if command, err := s.bindCommand("42", "http://127.0.0.1:48857"); command != "" || err != nil {
		t.Fatal(command, err)
	}
	if s.service != nil || s.taskCancel != nil {
		t.Fatal("preview executed a real bind")
	}
	p.advance(20 * time.Second)
	if s.busy || s.binding || s.taskCancel != nil || s.service != nil || s.engineState.State != "running" {
		t.Fatal("preview bind did not stay in memory", s.busy, s.engineState.State)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewScenesAllLoadAndSaveSettingsPreservesProxy(t *testing.T) {
	home := isolatePreviewHome(t)
	if len(previewScenes) == 0 || previewSceneZhLabel(previewScenes[0].labelKey) != "测评 · 环境未就绪" {
		t.Fatalf("previewScenes[0] must be 测评 · 环境未就绪, got %+v", previewScenes)
	}

	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1120, 2200)
	for i, scene := range previewScenes {
		p.loadScene(i)
		label := previewSceneZhLabel(scene.labelKey)
		if label != "模型库 · 卡片视图" && label != "模型库 · 下载进行中与失败" && label != "模型库 · PolyStrata 引导安装与网络提示" && label != "模型库 · PolyStrata 模型包下载" && len(p.state.downloads) != 0 {
			t.Fatalf("scene %q unexpectedly seeded %d downloads", label, len(p.state.downloads))
		}
		p.themeMode = 1
		tt.Frame()
		for _, retiredFold := range []string{"报告详情", "间隔详情", "任务详情", "原始字段", "运行原始详情", "查看准备详情", "测评条件"} {
			if tt.HasText(retiredFold) {
				t.Fatalf("scene %q still renders retired card fold %q", label, retiredFold)
			}
		}
		p.themeMode = 2
		tt.Frame()
	}

	p.loadScene(0)
	p.dispatch(previewSettings{patch: map[string]json.RawMessage{
		"download_proxy": json.RawMessage(`"http://127.0.0.1:7890"`),
	}})
	if got := emptyText(p.state.settings.Effective.DownloadProxy); got != "http://127.0.0.1:7890" {
		t.Fatalf("Effective.DownloadProxy = %q, want http://127.0.0.1:7890", got)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewSceneCoverageRegistry(t *testing.T) {
	// Every scene in previewScenes must map to a real test file and test function symbol,
	// and that test file must explicitly reference the scene key or localized scene label
	// (scene 0 is the default launch scene of PreviewUITests.swift).
	type sceneOwner struct {
		file   string
		symbol string
	}
	swiftUI := filepath.Join("..", "..", "tests", "ui", "PreviewUITests.swift")
	interactiveSuites := map[string]sceneOwner{
		"preview.scene.task_preparation":           {swiftUI, "func benchmarkFromPreparationToReport("},
		"preview.scene.cli_outdated":               {"preview_updates_notifs_test.go", "func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery("},
		"preview.scene.task_ready":                 {"preview_test.go", "func TestPreviewOutOfBandActionsStayInMemory("},
		"preview.scene.task_running":               {"preview_benchmark_flow_test.go", "func TestPreviewBenchmarkRunningFailedSpeedAndResources("},
		"preview.scene.speed_running":              {"preview_benchmark_flow_test.go", "func TestPreviewBenchmarkRunningFailedSpeedAndResources("},
		"preview.scene.task_completed":             {"preview_reports_test.go", "func TestPreviewReportMultiRunWorkflowStaysInMemory("},
		"preview.scene.task_failed":                {"preview_benchmark_flow_test.go", "func TestPreviewBenchmarkRunningFailedSpeedAndResources("},
		"preview.scene.first_use_empty":            {swiftUI, "func firstUseWithoutLocalAssets("},
		"preview.scene.engines_local_and_dir":      {"preview_services_test.go", "func TestPreviewServiceParamsDrawerPresetsPortConflictAndLocalDir("},
		"preview.scene.engines_lmstudio_bind":      {"preview_services_test.go", "func TestPreviewServiceParamsDrawerPresetsPortConflictAndLocalDir("},
		"preview.scene.library_model_cards":        {"model_cards_test.go", "func TestModelCardsRenderMetadataAndHomepageActions("},
		"preview.scene.library_edge_states":        {"preview_library_rec_test.go", "func TestPreviewDownloadsPolystrataAndLibraryEdgeStates("},
		"preview.scene.resources_dense_missing":    {swiftUI, "func resourceChartsAndSourceSelection("},
		"preview.scene.resources_cpu_sensors":      {swiftUI, "func resourceChartsAndSourceSelection("},
		"preview.scene.report_compare_multi":       {"preview_reports_test.go", "func TestPreviewReportMultiRunWorkflowStaysInMemory("},
		"preview.scene.report_long_missing":        {"preview_reports_test.go", "func TestPreviewReportSpecialtyScenesInteractive("},
		"preview.scene.report_svg_pelican":         {"preview_reports_test.go", "func TestPreviewReportSpecialtyScenesInteractive("},
		"preview.scene.report_read_failed":         {"preview_reports_test.go", "func TestPreviewReportSpecialtyScenesInteractive("},
		"preview.scene.speed_history_results":      {"preview_benchmark_flow_test.go", "func TestPreviewBenchmarkRunningFailedSpeedAndResources("},
		"preview.scene.downloads_active_failed":    {"preview_library_rec_test.go", "func TestPreviewDownloadsPolystrataAndLibraryEdgeStates("},
		"preview.scene.downloads_polystrata_setup": {"preview_library_rec_test.go", "func TestPreviewDownloadsPolystrataAndLibraryEdgeStates("},
		"preview.scene.downloads_polystrata_model": {"preview_library_rec_test.go", "func TestPreviewDownloadsPolystrataAndLibraryEdgeStates("},
		"preview.scene.rec_mac48_first_use":        {"preview_library_rec_test.go", "func TestPreviewLibraryRecommendationsAcrossHardwareProfiles("},
		"preview.scene.rec_rtx5090_tiers":          {"preview_library_rec_test.go", "func TestPreviewLibraryRecommendationsAcrossHardwareProfiles("},
		"preview.scene.rec_rtx4070_tight":          {"preview_library_rec_test.go", "func TestPreviewLibraryRecommendationsAcrossHardwareProfiles("},
		"preview.scene.rec_existing_collapsed":     {"preview_library_rec_test.go", "func TestPreviewLibraryRecommendationsAcrossHardwareProfiles("},
		"preview.scene.rec_cpu_fallback":           {"preview_library_rec_test.go", "func TestPreviewLibraryRecommendationsAcrossHardwareProfiles("},
		"preview.scene.rec_blocked_disk":           {"preview_library_rec_test.go", "func TestPreviewLibraryRecommendationsAcrossHardwareProfiles("},
		"preview.scene.service_exited":             {"preview_services_test.go", "func TestPreviewServiceExitedAndOrphanRecovery("},
		"preview.scene.services_multi":             {"preview_services_test.go", "func TestPreviewMultiServicesUsageProbeAndDiscovery("},
		"preview.scene.service_params_drawer":      {"preview_services_test.go", "func TestPreviewServiceParamsDrawerPresetsPortConflictAndLocalDir("},
		"preview.scene.service_orphaned":           {"preview_services_test.go", "func TestPreviewServiceExitedAndOrphanRecovery("},
		"preview.scene.notifications_center":       {"preview_updates_notifs_test.go", "func TestPreviewNotificationsCenterAndDesignSystem("},
		"preview.scene.update_available":           {"preview_updates_notifs_test.go", "func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery("},
		"preview.scene.update_downloading":         {"preview_updates_notifs_test.go", "func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery("},
		"preview.scene.update_ready":               {"preview_updates_notifs_test.go", "func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery("},
		"preview.scene.update_error":               {"preview_updates_notifs_test.go", "func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery("},
		"preview.scene.design_system":              {"preview_updates_notifs_test.go", "func TestPreviewNotificationsCenterAndDesignSystem("},
		"preview.scene.nodes_pairing":              {"preview_nodes_test.go", "func TestPreviewNodeScenesStayInMemory("},
		"preview.scene.nodes_pairing_install":      {"preview_nodes_test.go", "func TestPreviewNodeScenesStayInMemory("},
		"preview.scene.nodes_pairing_confirm":      {"preview_nodes_test.go", "func TestPreviewNodeScenesStayInMemory("},
		"preview.scene.nodes_remote_services":      {"preview_nodes_test.go", "func TestPreviewNodeScenesStayInMemory("},
		"preview.scene.nodes_remote_library":       {"preview_nodes_test.go", "func TestPreviewSwitcherPopoverManagementAndRemoteLibrary("},
		"preview.scene.nodes_config_drawer":        {"preview_nodes_test.go", "func TestPreviewNodeScenesStayInMemory("},
		"preview.scene.nodes_report_compare":       {"preview_nodes_test.go", "func TestPreviewNodeScenesStayInMemory("},
		"preview.scene.sweep_config":               {"preview_sweep_test.go", "func TestPreviewSweepScenesRenderAndStayInMemory("},
		"preview.scene.sweep_running":              {"preview_sweep_test.go", "func TestPreviewSweepScenesRenderAndStayInMemory("},
		"preview.scene.sweep_partial_failed":       {"preview_sweep_test.go", "func TestPreviewSweepScenesRenderAndStayInMemory("},
		"preview.scene.sweep_completed":            {"preview_sweep_test.go", "func TestPreviewSweepScenesRenderAndStayInMemory("},
		"preview.scene.sweep_combo_config":         {"preview_sweep_combo_test.go", "func TestPreviewSweepComboScenesRenderRoundsAndRecommendation("},
		"preview.scene.sweep_combo_round1":         {"preview_sweep_combo_test.go", "func TestPreviewSweepComboScenesRenderRoundsAndRecommendation("},
		"preview.scene.sweep_combo_round2":         {"preview_sweep_combo_test.go", "func TestPreviewSweepComboScenesRenderRoundsAndRecommendation("},
		"preview.scene.sweep_combo_recommended":    {"preview_sweep_combo_test.go", "func TestPreviewSweepComboScenesRenderRoundsAndRecommendation("},
		"preview.scene.sweep_combo_no_qualified":   {"preview_sweep_combo_test.go", "func TestPreviewSweepComboScenesRenderRoundsAndRecommendation("},
		"preview.scene.sweep_remote_paused":        {"preview_sweep_combo_test.go", "func TestPreviewSweepComboScenesRenderRoundsAndRecommendation("},
	}
	cache := map[string]string{}
	for _, scene := range previewScenes {
		owner, ok := interactiveSuites[scene.labelKey]
		if !ok || owner.file == "" || owner.symbol == "" {
			t.Fatalf("preview scene %q (%s) has no registered interactive E2E test suite", scene.labelKey, previewSceneZhLabel(scene.labelKey))
		}
		src, loaded := cache[owner.file]
		if !loaded {
			raw, err := os.ReadFile(owner.file)
			if err != nil {
				t.Fatalf("scene %q test file %q unreadable: %v", scene.labelKey, owner.file, err)
			}
			src = string(raw)
			cache[owner.file] = src
		}
		if !strings.Contains(src, owner.symbol) {
			t.Fatalf("scene %q registered symbol %q missing in %s", scene.labelKey, owner.symbol, owner.file)
		}
		zhLabel := previewSceneZhLabel(scene.labelKey)
		if !strings.Contains(src, scene.labelKey) && !strings.Contains(src, zhLabel) {
			t.Fatalf("scene %q (%s) is not referenced in registered test file %s", scene.labelKey, zhLabel, owner.file)
		}
	}
	if len(interactiveSuites) != len(previewScenes) {
		t.Fatalf("interactiveSuites count (%d) != previewScenes count (%d); prune stale entries", len(interactiveSuites), len(previewScenes))
	}
}
