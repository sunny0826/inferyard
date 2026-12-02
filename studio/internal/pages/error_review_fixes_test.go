package pages

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestStartupTimeoutTranslationParity(t *testing.T) {
	for _, loc := range []string{l10n.LanguageZhHans, l10n.LanguageEn} {
		restore := l10n.SetTestLocale(loc)
		msg, ok := humanKnown("startup_timeout")
		restore()
		if !ok || strings.TrimSpace(msg) == "" || strings.Contains(msg, "startup_timeout") {
			t.Fatalf("[%s] expected localized copy for startup_timeout, got ok=%v msg=%q", loc, ok, msg)
		}
	}
}

func TestStandaloneModelCardDismissesSvcErrorAndShowsSubsequentFailures(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	const modelName = "Qwen3-8B-Q4_K_M.gguf"
	const modelPath = "/models/Qwen3-8B-Q4_K_M.gguf"
	model := core.ModelAsset{Name: modelName, Format: "gguf", Path: modelPath, Available: true}

	s := readyState("library")
	s.libraryTab = libraryTabModels
	s.registry = core.Registry{Models: []core.ModelAsset{model}}
	s.engineState = core.EngineState{
		ServiceID:  "svc-qwen-1",
		Origin:     core.EngineOriginStandalone,
		State:      "failed",
		Model:      modelPath,
		ModelName:  modelName,
		StartedAt:  "2026-12-02T10:00:00Z",
		StartTicks: 1001,
		Pid:        4100,
		LogPath:    "/tmp/engine-1.log",
		Error:      &core.ApiError{Code: "engine_exited", Message: "CUDA error: illegal memory access"},
	}

	tt := ui.NewTester(s.view, 1280, 960)
	tt.Frame()
	settleMotion(tt)

	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "failed" {
		t.Fatalf("expected standaloneRowState == 'failed' before dismiss, got %q", rowState)
	}
	wantFirstSummary := human("engine_exited") + " · CUDA error: illegal memory access"
	if _, ok := tt.Find(wantFirstSummary); !ok {
		t.Fatalf("expected model card subrow to surface %q", wantFirstSummary)
	}

	// Click × on model card when lastErrors is nil and only svc.Error is set.
	click(t, tt, l10n.TR("models.serve.action.dismiss_error")+" · "+modelName)
	tt.Frame()

	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "" {
		t.Fatalf("expected standaloneRowState == '' after dismissing svc.Error, got %q", rowState)
	}
	if _, ok := tt.Find(wantFirstSummary); ok {
		t.Fatal("expected dismissed svc.Error to be cleared from model card")
	}

	// A new failure with a different run signature (Pid / StartedAt / Error) must NOT be suppressed.
	s.engineState.StartedAt = "2026-12-02T10:05:00Z"
	s.engineState.Pid = 4101
	s.engineState.Error = &core.ApiError{Code: "engine_start_failed", Message: "bind address already in use"}
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "failed" {
		t.Fatalf("expected subsequent failure with new signature to surface as 'failed', got %q", rowState)
	}
	wantSecondSummary := human("engine_start_failed") + " · bind address already in use"
	if _, ok := tt.Find(wantSecondSummary); !ok {
		t.Fatalf("expected subsequent failure diagnostic %q to render on model card", wantSecondSummary)
	}

	// Dismiss again, then simulate starting the model again (markStandalonePreparing) and failing with identical state.
	click(t, tt, l10n.TR("models.serve.action.dismiss_error")+" · "+modelName)
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "" {
		t.Fatalf("expected second dismiss to clear model card state, got %q", rowState)
	}
	s.markStandalonePreparing(core.StandaloneStartRequest{Model: modelName, Engine: "llama-cpp", ContextSize: 8192})
	s.standalone.setPreparing(modelName, false)
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "failed" {
		t.Fatalf("expected new StartStandalone attempt to clear dismissedSvcErrors so repeat failure shows, got %q", rowState)
	}
}

func TestLaunchStandaloneRequestBindsFailurePageToOrigin(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	svc, err := core.New(context.Background(), core.Options{
		SettingsPath: filepath.Join(t.TempDir(), "settings.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	s := readyState("library")
	s.ctx = context.Background()
	s.service = svc
	updates := make(chan func(), 2)
	s.updateWindow = func(fn func()) { updates <- fn }

	s.launchStandaloneRequest(core.StandaloneStartRequest{
		Model:       "Qwen3-8B-Q4_K_M.gguf",
		Engine:      "llama-cpp",
		ContextSize: 8192,
	})

	// User navigates away to "reports" before StartStandalone UI callback runs.
	s.selected = "reports"

	select {
	case apply := <-updates:
		apply()
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for launchStandaloneRequest completion")
	}

	if s.failure == nil {
		t.Fatal("expected StartStandalone on unconfigured service to set s.failure")
	}
	if s.failurePage != "library" {
		t.Fatalf("expected failurePage bound to origin 'library', got %q", s.failurePage)
	}

	tt := ui.NewTester(s.view, 1120, 800)
	tt.Frame()
	if s.failure != nil {
		t.Fatal("expected origin-bound 'library' failure banner to clear instead of rendering on 'reports'")
	}
}
