package pages

import (
	"context"
	"encoding/json"
	"os"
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

func TestEngineStateLineRendersLocalizedReasonAndErrorDetail(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	eng := core.EngineAsset{
		Name:   "llama-b5000",
		Family: "llama-cpp",
		Path:   "/engines/llama-b5000/llama-server",
	}
	s := readyState("library")
	s.libraryTab = libraryTabEngines
	s.registry = core.Registry{Engines: []core.EngineAsset{eng}}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			eng.Name: {
				State:  core.EngineCheckUnknown,
				Reason: "engine_version_query_failed",
				Detail: "dyld: Library not loaded: libggml-metal.dylib",
			},
		},
	}

	stateLine := s.engineStateLine(eng)
	wantReason := l10n.TRf("engine.detail.unverified_reason", "reason", human("engine_version_query_failed"))
	if !strings.Contains(stateLine, wantReason) {
		t.Fatalf("expected localized reason %q in engineStateLine, got %q", wantReason, stateLine)
	}
	if !strings.Contains(stateLine, "libggml-metal.dylib") {
		t.Fatalf("expected underlying library error in engineStateLine, got %q", stateLine)
	}

	tt := ui.NewTester(s.view, 1280, 960)
	tt.Frame()
	if _, ok := tt.Find(stateLine); !ok {
		t.Fatalf("expected models page engine card subtitle to render %q", stateLine)
	}
}

func TestRestartRunningServiceBindsFailurePageToOriginAcrossStopAndStart(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	t.Run("local stop failure after navigating away binds failurePage to services", func(t *testing.T) {
		dir := t.TempDir()
		workspace := filepath.Join(dir, "ws")
		ownersDir := filepath.Join(workspace, "engine-owners")
		if err := os.MkdirAll(ownersDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ownersDir, "svc-stop-fail.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		settingsRaw, _ := json.Marshal(core.UserSettings{WorkspaceRoot: &workspace})
		settingsPath := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(settingsPath, settingsRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		svc, err := core.New(context.Background(), core.Options{SettingsPath: settingsPath})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Shutdown(context.Background())

		s := readyState("services")
		s.ctx = context.Background()
		s.service = svc
		s.managedServices = []core.EngineState{{
			ServiceID:  "svc-stop-fail",
			State:      "running",
			Origin:     core.EngineOriginStandalone,
			ModelName:  "Qwen3-8B-Q4_K_M.gguf",
			EngineName: "llama-cpp",
		}}
		updates := make(chan func(), 4)
		s.updateWindow = func(fn func()) { updates <- fn }

		s.launchOrRestartService(core.StandaloneStartRequest{
			Model:       "Qwen3-8B-Q4_K_M.gguf",
			Engine:      "llama-cpp",
			ContextSize: 8192,
		}, "svc-stop-fail")

		s.selected = "reports"

		select {
		case apply := <-updates:
			apply()
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for stop failure UI callback")
		}
		if s.failure == nil {
			t.Fatal("expected stop failure to set s.failure")
		}
		if s.failurePage != "services" {
			t.Fatalf("expected failurePage == 'services' on stop failure, got %q", s.failurePage)
		}
	})

	t.Run("local stop succeeds then subsequent StartStandalone failure binds failurePage to services", func(t *testing.T) {
		svc, err := core.New(context.Background(), core.Options{
			SettingsPath: filepath.Join(t.TempDir(), "settings.json"),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Shutdown(context.Background())

		s := readyState("services")
		s.ctx = context.Background()
		s.service = svc
		s.managedServices = []core.EngineState{{
			ServiceID:  "svc-restart-start-fail",
			State:      "running",
			Origin:     core.EngineOriginStandalone,
			ModelName:  "Qwen3-8B-Q4_K_M.gguf",
			EngineName: "llama-cpp",
		}}
		updates := make(chan func(), 4)
		s.updateWindow = func(fn func()) { updates <- fn }

		s.launchOrRestartService(core.StandaloneStartRequest{
			Model:       "Qwen3-8B-Q4_K_M.gguf",
			Engine:      "llama-cpp",
			ContextSize: 8192,
		}, "")

		// Switch page while stop is in flight, before stop's UI callback triggers StartStandalone.
		s.selected = "reports"

		for step := range 2 {
			select {
			case apply := <-updates:
				apply()
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out at step %d waiting for restart callbacks", step)
			}
		}
		if s.failure == nil {
			t.Fatal("expected subsequent StartStandalone failure to set s.failure")
		}
		if s.failurePage != "services" {
			t.Fatalf("expected failurePage == 'services' on post-stop StartStandalone failure, got %q", s.failurePage)
		}
	})

	t.Run("remote restart stop and start failures bind failurePage to services", func(t *testing.T) {
		for _, failAtStop := range []bool{true, false} {
			s := readyState("services")
			s.ctx = context.Background()
			s.nodes.activeID = "node-1"
			s.nodes.snapshots = []core.NodeSnapshot{{
				Record: core.NodeRecord{NodeID: "node-1", DisplayName: "Remote"},
				Online: true,
				Services: []core.EngineState{{
					ServiceID:  "remote-svc-1",
					State:      "running",
					Origin:     core.EngineOriginStandalone,
					ModelName:  "Qwen3-8B-Q4_K_M.gguf",
					EngineName: "llama-cpp",
				}},
			}}
			updates := make(chan func(), 4)
			s.updateWindow = func(fn func()) { updates <- fn }
			s.nodes.stopTargetServiceFn = func(context.Context, string, string) (core.EngineState, *core.ApiError) {
				if failAtStop {
					return core.EngineState{}, core.Err("service_stop_timeout")
				}
				return core.EngineState{State: "stopped"}, nil
			}
			s.nodes.startTargetServiceFn = func(context.Context, string, core.StandaloneStartRequest) (core.EngineState, *core.ApiError) {
				return core.EngineState{}, core.Err("engine_start_failed")
			}

			s.launchOrRestartService(core.StandaloneStartRequest{
				Model:       "Qwen3-8B-Q4_K_M.gguf",
				Engine:      "llama-cpp",
				ContextSize: 8192,
			}, "")
			s.selected = "reports"

			steps := 2
			if failAtStop {
				steps = 1
			}
			for range steps {
				select {
				case apply := <-updates:
					apply()
				case <-time.After(3 * time.Second):
					t.Fatalf("remote failAtStop=%v timed out", failAtStop)
				}
			}
			if s.failure == nil || s.failurePage != "services" {
				t.Fatalf("remote failAtStop=%v: got failure=%+v failurePage=%q, want 'services'", failAtStop, s.failure, s.failurePage)
			}
		}
	})
}
