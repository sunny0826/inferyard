package pages

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestResetActivePageClearsTransientStateAndPreservesDirtySelections(t *testing.T) {
	s := &viewState{
		selected:          "services",
		serviceParams:     serviceParamsDrawerState{open: true, model: "qwen3"},
		serviceUsage:      serviceUsageDrawerState{open: true, baseURL: "http://127.0.0.1:8080/v1"},
		extCheckDialog:    extConnCheckDialogState{open: true},
		standalone:        standaloneServeState{drawerOpen: true, modelName: "qwen3"},
		downloadsUI:       &downloadsUIState{modelDrawerOpen: true, engineDrawerOpen: true},
		libraryHwExpanded: true,
		settingsTab:       settingsTabAbout,
		detailID:          "task-1",
		detailCaseID:      "case-2",
		benchmarksTab:     benchmarksTabHistory,
		historyFromFlow:   true,
		historyDetailPath: "/tmp/run-1",
		benchFlowOpen:     true,
		reportDialogOpen:  true,
		nodes: nodeViewState{
			compareOpen:         true,
			comparePickerOpen:   true,
			reportSyncOpen:      true,
			remoteModelDetails:  "m-1",
			remoteEngineDetails: "llama-cpp",
			hwExpanded:          true,
		},
	}

	s.resetActivePage("services")
	if s.serviceParams.open || s.serviceUsage.open || s.extCheckDialog.open {
		t.Fatalf("expected services drawers/dialogs closed, got params=%v usage=%v ext=%v",
			s.serviceParams.open, s.serviceUsage.open, s.extCheckDialog.open)
	}

	s.resetActivePage("library")
	if s.standalone.drawerOpen || s.downloadsUI.modelDrawerOpen || s.downloadsUI.engineDrawerOpen ||
		s.nodes.remoteModelDetails != "" || s.nodes.remoteEngineDetails != "" ||
		s.libraryHwExpanded || s.nodes.hwExpanded {
		t.Fatalf("expected library drawers and hardware expansions closed")
	}

	s.resetActivePage("settings")
	if s.settingsTab != settingsTabGeneral {
		t.Fatalf("expected settingsTab reset to general, got %d", s.settingsTab)
	}

	// Clean reportChoices should close reportDialogOpen on benchmarks/reports reset.
	s.resetActivePage("benchmarks")
	if s.detailID != "" || s.detailCaseID != "" || s.benchmarksTab != benchmarksTabTasks ||
		s.historyDetailPath != "" || s.benchFlowOpen || s.reportDialogOpen {
		t.Fatalf("expected benchmarks transient state cleared")
	}

	// Dirty reportChoices must preserve reportDialogOpen across benchmarks & reports reset.
	s.reportDialogOpen = true
	s.reportChoices.Add("/tmp/run-1")
	s.resetActivePage("reports")
	if s.nodes.compareOpen || s.nodes.comparePickerOpen || s.nodes.reportSyncOpen {
		t.Fatalf("expected reports transient dialogs closed")
	}
	if !s.reportDialogOpen {
		t.Fatalf("expected dirty reportDialogOpen preserved when reportChoices non-empty")
	}

	s.reportChoices.Clear()
	s.resetActivePage("reports")
	if s.reportDialogOpen {
		t.Fatalf("expected clean reportDialogOpen closed when reportChoices empty")
	}
}

func TestPageScrollUsesIndependentTabKeys(t *testing.T) {
	s := &viewState{selected: "benchmarks", benchmarksTab: benchmarksTabTasks}
	tasksScroll := s.pageScroll()
	s.benchmarksTab = benchmarksTabHistory
	historyScroll := s.pageScroll()
	if tasksScroll == historyScroll {
		t.Fatal("expected distinct ScrollState for benchmarks tasks vs history tabs")
	}

	s.selected = "reports"
	s.reportsTab = reportsTabList
	listScroll := s.pageScroll()
	s.reportsTab = reportsTabSpeed
	speedScroll := s.pageScroll()
	if listScroll == speedScroll {
		t.Fatal("expected distinct ScrollState for reports list vs speed tabs")
	}
}

func TestFormatAboutCopyTextIncludesStudioPlatformHeader(t *testing.T) {
	cliVer := "0.0.25"
	got := formatAboutCopyText("en", core.BuildInfo{
		Version:   "0.0.25",
		BuildTime: "2026-11-30T00:00:00Z",
		GitCommit: "abcdef1",
	}, core.InferyardProbe{
		Status:  "ok",
		Version: &cliVer,
	})
	wantHeader := fmt.Sprintf("InferYard Studio (%s/%s)", runtime.GOOS, runtime.GOARCH)
	lines := strings.Split(got, "\n")
	if len(lines) < 5 || lines[0] != wantHeader {
		t.Fatalf("expected first line %q with 5+ lines, got:\n%s", wantHeader, got)
	}
	if !strings.Contains(got, "Version: v0.0.25") || !strings.Contains(got, "CLI Version: v0.0.25") || !strings.Contains(got, "abcdef1") {
		t.Fatalf("expected build and CLI metadata in copy text, got:\n%s", got)
	}
}

func TestEnglishPluralCatalogRulesAndUnitConsistency(t *testing.T) {
	cases := []struct {
		key  string
		kv   []any
		want string
	}{
		{"nodes.config.tile.cores", []any{"cores", 1}, "1 core"},
		{"nodes.config.tile.cores", []any{"cores", 2}, "2 cores"},
		{"device.hardware.cpu_value", []any{"model", "M4 Max", "cores", "1"}, "M4 Max · 1 core"},
		{"device.hardware.cpu_value", []any{"model", "M4 Max", "cores", "16"}, "M4 Max · 16 cores"},
		{"reports.detail.profile.engine_value", []any{"engine", "llama-server", "backend", "Metal", "threads", "1"}, "llama-server · Metal · 1 thread"},
		{"reports.detail.profile.engine_value", []any{"engine", "llama-server", "backend", "Metal", "threads", "8"}, "llama-server · Metal · 8 threads"},
		{"reports.svg.meta_bytes", []any{"bytes", 1}, "1 byte"},
		{"reports.svg.meta_bytes", []any{"bytes", 1024}, "1,024 bytes"},
		{"update.workload.runs_only", []any{"runs", 1}, "1 benchmark task is currently running and must be stopped before installing the update."},
		{"update.workload.runs_only", []any{"runs", 2}, "2 benchmark tasks are currently running and must be stopped before installing the update."},
		{"update.workload.downloads_only", []any{"downloads", 1}, "1 download task is currently running and must be stopped before installing the update."},
		{"update.workload.downloads_only", []any{"downloads", 2}, "2 download tasks are currently running and must be stopped before installing the update."},
		{"downloads.starter.options_count_badge", []any{"count", 1}, "1 option"},
		{"downloads.starter.options_count_badge", []any{"count", 3}, "3 options"},
		{"downloads.starter.options_total", []any{"count", 1}, "1 option"},
		{"downloads.starter.options_total", []any{"count", 2}, "2 options"},
		{"speed.select.spec_summary", []any{"bundle", "zh-context-speed", "samples", 1}, "zh-context-speed · 1 run · 256 output tokens each"},
		{"speed.select.spec_summary", []any{"bundle", "zh-context-speed", "samples", 5}, "zh-context-speed · 5 runs · 256 output tokens each"},
	}
	for _, tc := range cases {
		if got := l10n.Tf("en", tc.key, tc.kv...); got != tc.want {
			t.Errorf("Tf(en, %q, %v) = %q, want %q", tc.key, tc.kv, got, tc.want)
		}
	}

	// Hard contract: zh-Hans speed.select.spec_summary keeps singular "token" per glossary.
	if gotZh := l10n.Tf("zh-Hans", "speed.select.spec_summary", "bundle", "zh-context-speed", "samples", 5); gotZh != "zh-context-speed · 5 次测量 · 每次输出 256 token" {
		t.Fatalf("unexpected zh-Hans speed.select.spec_summary: %q", gotZh)
	}

	v := int64(512)
	if got := formatBytes(&v); got != "512 B" {
		t.Fatalf("formatBytes(512) = %q, want 512 B", got)
	}
	if got := deviceBytes(json.Number("512")); got != "512 B" {
		t.Fatalf("deviceBytes(512) = %q, want 512 B", got)
	}
	if got := formatRate(512); got != "512 B/s" {
		t.Fatalf("formatRate(512) = %q, want 512 B/s", got)
	}
	if got := kvValue(nil, "binary_path", "/opt/inferyard/engines/llama-server"); got != "/opt/inferyard/engines/llama-server" {
		t.Fatalf("kvValue stripped parent directories: got %q", got)
	}
}
