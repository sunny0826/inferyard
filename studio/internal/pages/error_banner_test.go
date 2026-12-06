package pages

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestErrorRecoveryBannerHeaderAlignmentAndDiagnosticsFold(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	longLog := strings.Join([]string{
		"...rsation-cache-mib 2048 --max-context 8192 --mmap-experts --vision --conversation-cache-min-tokens 1024 --draft-costs config/strata/draft-costs/preview-model-q2_0-sample.costs --draft-costs-key engine file 5369792 bytes",
		"strata generate: memory guard: limit 64.0 GiB (source: meminfo), current 21.0 GiB, reclaimable cache credited 0.0 GiB; available 43.0 GiB (MemAvailable 43.0 GiB), floor 2560 MiB",
		"strata generate: native_experts.txt: layer 0 blob is 1382400 B but its formats make 884736",
	}, "\n")

	s := readyState("services")
	s.engineState = core.EngineState{
		State:   "failed",
		LogPath: "/tmp/strata-service.log",
		Error: &core.ApiError{
			Code:        "engine_exited",
			Message:     l10n.TR("core.engine.err.exited"),
			Limitations: []string{"context_budget_exceeded"},
			Details: map[string]any{
				"log_tail": longLog,
			},
		},
	}

	tt := testUI(s.view, 1120, 820)
	tt.SetScale(2)
	tt.Frame()
	settleMotion(tt)

	titleRect, ok := tt.Find(l10n.TR("services.failed.title"))
	if !ok {
		t.Fatal("expected failed managed service title")
	}
	copyInfo, ok := tt.AccessByRole(ui.RoleButton, l10n.TR("common.error.copy_diagnostics"))
	if !ok {
		t.Fatal("expected copy diagnostics button")
	}
	logInfo, ok := tt.AccessByRole(ui.RoleButton, l10n.TR("services.card.action.log"))
	if !ok {
		t.Fatal("expected open log button")
	}

	// Actions must sit on the right of the header row aligned with the title, not dropped onto a standalone row below.
	if copyInfo.Bounds.X <= titleRect.X+titleRect.W {
		t.Fatalf("expected copy diagnostics button to the right of title: title=%+v copy=%+v", titleRect, copyInfo.Bounds)
	}
	if logInfo.Bounds.X <= copyInfo.Bounds.X {
		t.Fatalf("expected open log button to follow copy diagnostics button: copy=%+v log=%+v", copyInfo.Bounds, logInfo.Bounds)
	}
	if math.Abs(float64(copyInfo.Bounds.Y-titleRect.Y)) > 16 {
		t.Fatalf("expected header actions vertically aligned with title row: titleY=%.1f copyY=%.1f", titleRect.Y, copyInfo.Bounds.Y)
	}

	if _, ok := tt.Find(l10n.TR("core.engine.err.exited")); !ok {
		t.Fatal("expected detail message to render inline without losing text")
	}
	logRect, ok := tt.Find(longLog)
	if !ok || logRect.H <= 0 || logRect.W <= 0 {
		t.Fatalf("expected monospace log tail to render with non-zero bounds, ok=%v rect=%+v", ok, logRect)
	}
	if _, ok := tt.Find("engine_exited"); ok {
		t.Fatal("expected raw error code hidden until Error Details fold is expanded")
	}

	snapDir := strings.TrimSpace(os.Getenv("STUDIO_SNAPSHOT_DIR"))
	if snapDir != "" {
		saveTesterPNG(t, tt, filepath.Join(snapDir, "services-failed-collapsed-light.png"))
	}

	click(t, tt, l10n.TR("common.error.details"))
	tt.Frame()
	settleMotion(tt)

	if _, ok := tt.Find(l10n.TR("common.error.code_label")); !ok {
		t.Fatal("expected code label when Error Details fold is expanded")
	}
	if _, ok := tt.Find("engine_exited"); !ok {
		t.Fatal("expected engine_exited code chip when Error Details fold is expanded")
	}
	if _, ok := tt.Find(l10n.TR("common.error.limitations_label")); !ok {
		t.Fatal("expected limitations label when Error Details fold is expanded")
	}
	if _, ok := tt.Find("context_budget_exceeded"); !ok {
		t.Fatal("expected limitation chip when Error Details fold is expanded")
	}

	if snapDir != "" {
		saveTesterPNG(t, tt, filepath.Join(snapDir, "services-failed-expanded-light.png"))

		tt.SetDark(true)
		tt.Frame()
		settleMotion(tt)
		saveTesterPNG(t, tt, filepath.Join(snapDir, "services-failed-expanded-dark.png"))

		// Capture clean scene matching user's exact screenshot (without extra limitation line).
		sClean := readyState("services")
		sClean.engineState = core.EngineState{
			State:   "failed",
			LogPath: "/tmp/strata-service.log",
			Error: &core.ApiError{
				Code:    "engine_exited",
				Message: l10n.TR("core.engine.err.exited"),
				Details: map[string]any{"log_tail": longLog},
			},
		}
		ttClean := testUI(sClean.view, 1120, 760)
		ttClean.SetScale(2)
		ttClean.Frame()
		click(t, ttClean, l10n.TR("common.error.details"))
		ttClean.Frame()
		settleMotion(ttClean)
		saveTesterPNG(t, ttClean, filepath.Join(snapDir, "services-failed-clean-light.png"))

		// Also capture English expanded view to verify bilingual alignment.
		restoreEn := l10n.SetTestLocale(l10n.LanguageEn)
		sEn := readyState("services")
		sEn.engineState = core.EngineState{
			State:   "failed",
			LogPath: "/tmp/strata-service.log",
			Error: &core.ApiError{
				Code:        "engine_exited",
				Message:     l10n.TR("core.engine.err.exited"),
				Limitations: []string{"context_budget_exceeded"},
				Details:     map[string]any{"log_tail": longLog},
			},
		}
		ttEn := testUI(sEn.view, 1120, 760)
		ttEn.SetScale(2)
		ttEn.Frame()
		click(t, ttEn, l10n.TR("common.error.details"))
		ttEn.Frame()
		settleMotion(ttEn)
		saveTesterPNG(t, ttEn, filepath.Join(snapDir, "services-failed-expanded-en.png"))
		restoreEn()
	}
}

func TestExitedServiceCardRendersUnifiedSurfaceAndLogBlock(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	code := 137
	s := readyState("services")
	s.syncExitedNotices([]core.ServiceExitNotice{{
		ID:         "exit-1",
		ServiceID:  "svc-1",
		Model:      "qwen3.8-flash-next-q2_0",
		Engine:     "strata-v0.2.26",
		Port:       8080,
		LogPath:    "/tmp/strata.log",
		DetectedAt: "2026-12-06T08:30:00Z",
		ExitCode:   &code,
		WhileAway:  true,
		Hint:       core.ExitHintOOM,
		LogTail: []string{
			"strata generate: memory guard: limit 64.0 GiB, available 43.0 GiB",
			"strata generate: native_experts.txt: layer 0 blob is 1382400 B but its formats make 884736",
		},
	}})

	tt := testUI(s.view, 1120, 760)
	tt.SetScale(2)
	tt.Frame()
	settleMotion(tt)

	if _, ok := tt.Find(l10n.TR("services.exited.title")); !ok {
		t.Fatal("expected exited service title")
	}
	if _, ok := tt.Find(l10n.TR("core.service.exit_hint.oom")); !ok {
		t.Fatal("expected OOM exit hint")
	}
	if snapDir := strings.TrimSpace(os.Getenv("STUDIO_SNAPSHOT_DIR")); snapDir != "" {
		saveTesterPNG(t, tt, filepath.Join(snapDir, "services-exited-light.png"))
	}
}

func TestDiagnosticLogBlockBoundsVeryLongLogHeight(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	lines := make([]string, 0, 60)
	for i := range 60 {
		lines = append(lines, "strata generate: line "+strings.Repeat("x", 24)+" #"+string(rune('A'+(i%26))))
	}
	const tailSentinel = "strata generate: final-tail-line-sentinel"
	lines = append(lines, tailSentinel)
	fullLog := strings.Join(lines, "\n")

	s := readyState("services")
	s.engineState = core.EngineState{
		State:   "failed",
		LogPath: "/tmp/huge.log",
		Error: &core.ApiError{
			Code:    "engine_exited",
			Message: l10n.TR("core.engine.err.exited"),
			Details: map[string]any{
				"log_tail": fullLog,
			},
		},
	}

	tt := testUI(s.view, 1120, 820)
	tt.Frame()
	settleMotion(tt)

	titleRect, ok := tt.Find(l10n.TR("services.failed.title"))
	if !ok {
		t.Fatal("expected failed title")
	}
	detailsRect, ok := tt.Find(l10n.TR("common.error.details"))
	if !ok {
		t.Fatal("expected error details fold trigger")
	}
	if span := detailsRect.Y - titleRect.Y; span > 360 {
		t.Fatalf("expected long log tail to stay bounded inside scroll container, got vertical span %.1fpx", span)
	}
	if _, ok := tt.Find(fullLog); !ok {
		t.Fatal("expected full long log including tail sentinel to remain present inside scroll viewport")
	}

	// Verify minimum window width (800px), largest font scale, dark mode, and high contrast render cleanly without overflow.
	tt.SetSize(800, 720)
	tt.SetDark(true)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, HighContrast: true, TextScale: 1.15})
	tt.Frame()
	settleMotion(tt)
	copyInfo, ok := tt.AccessByRole(ui.RoleButton, l10n.TR("common.error.copy_diagnostics"))
	if !ok || copyInfo.Bounds.X+copyInfo.Bounds.W > 800 {
		t.Fatalf("expected copy diagnostics button visible within 800px window, ok=%v bounds=%+v", ok, copyInfo.Bounds)
	}
}

func saveTesterPNG(t *testing.T, tt *ui.Tester, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode png %s: %v", path, err)
	}
}
