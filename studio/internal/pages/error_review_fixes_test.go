package pages

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestStartupTimeoutTranslationParity(t *testing.T) {
	for _, loc := range []string{l10n.LanguageZhHans, l10n.LanguageEn} {
		t.Run(loc, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(loc))
			if msg, ok := humanKnown("startup_timeout"); !ok || strings.TrimSpace(msg) == "" || strings.Contains(msg, "startup_timeout") {
				t.Fatalf("expected localized copy for startup_timeout, got ok=%v msg=%q", ok, msg)
			}
		})
	}
}

func TestStandaloneModelCardDismissesSvcErrorAndShowsSubsequentFailures(t *testing.T) {
	t.Cleanup(l10n.SetTestLocale(l10n.LanguageZhHans))
	const modelName, modelPath = "Qwen3-8B-Q4_K_M.gguf", "/models/Qwen3-8B-Q4_K_M.gguf"
	model := core.ModelAsset{Name: modelName, Format: "gguf", Path: modelPath, Available: true}

	s := readyState("models")
	s.modelsTab = modelsTabInstalled
	s.registry = core.Registry{Models: []core.ModelAsset{model}}
	s.engineState = core.EngineState{
		ServiceID: "svc-qwen-1", Origin: core.EngineOriginStandalone, State: "failed",
		Model: modelPath, ModelName: modelName, StartedAt: "2026-12-02T10:00:00Z", StartTicks: 1001, Pid: 4100, LogPath: "/tmp/engine-1.log",
		Error: &core.ApiError{Code: "engine_exited", Message: "CUDA error: illegal memory access"},
	}

	tt := testUI(s.view, 1280, 960)
	tt.Frame()
	settleMotion(tt)
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "failed" {
		t.Fatalf("expected standaloneRowState == 'failed', got %q", rowState)
	}
	wantFirst := human("engine_exited") + " · CUDA error: illegal memory access"
	requireFind(t, tt, wantFirst)

	click(t, tt, l10n.TR("models.serve.action.dismiss_error")+" · "+modelName)
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "" {
		t.Fatalf("expected '' after dismiss, got %q", rowState)
	}
	if _, ok := tt.Find(wantFirst); ok {
		t.Fatal("dismissed svc.Error remained on model card")
	}

	s.engineState.StartedAt, s.engineState.Pid = "2026-12-02T10:05:00Z", 4101
	s.engineState.Error = &core.ApiError{Code: "engine_start_failed", Message: "bind address already in use"}
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "failed" {
		t.Fatalf("expected subsequent failure 'failed', got %q", rowState)
	}
	requireFind(t, tt, human("engine_start_failed")+" · bind address already in use")

	click(t, tt, l10n.TR("models.serve.action.dismiss_error")+" · "+modelName)
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "" {
		t.Fatalf("expected '' after second dismiss, got %q", rowState)
	}
	s.markStandalonePreparing(core.StandaloneStartRequest{Model: modelName, Engine: "llama-cpp", ContextSize: 8192})
	s.standalone.setPreparing(modelName, false)
	tt.Frame()
	if rowState, _, _, _, _ := s.standaloneRowState(model); rowState != "failed" {
		t.Fatalf("new StartStandalone attempt did not clear dismissedSvcErrors: %q", rowState)
	}
}

func TestLaunchStandaloneRequestBindsFailurePageToOrigin(t *testing.T) {
	t.Cleanup(l10n.SetTestLocale(l10n.LanguageZhHans))
	svc, _ := newTestService(t, core.UserSettings{}, nil)
	s := readyState("models")
	s.ctx, s.service = context.Background(), svc
	drain := withWindowUpdates(s, 2)

	s.launchStandaloneRequest(core.StandaloneStartRequest{Model: "Qwen3-8B-Q4_K_M.gguf", Engine: "llama-cpp", ContextSize: 8192})
	s.selected = "reports"
	drain(t, 1)
	if s.failure == nil || s.failurePage != "models" {
		t.Fatalf("got failure=%+v page=%q, want non-nil and models", s.failure, s.failurePage)
	}
	testUI(s.view, 1120, 800).Frame()
	if s.failure != nil {
		t.Fatal("origin-bound 'models' failure banner did not clear on 'reports'")
	}
}

func TestEngineStateLineRendersLocalizedReasonAndErrorDetail(t *testing.T) {
	t.Cleanup(l10n.SetTestLocale(l10n.LanguageZhHans))
	eng := core.EngineAsset{Name: "llama-b5000", Family: "llama-cpp", Path: "/engines/llama-b5000/llama-server"}
	s := readyState("engines")
	s.registry = core.Registry{Engines: []core.EngineAsset{eng}}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			eng.Name: {State: core.EngineCheckUnknown, Reason: "engine_version_query_failed", Detail: "dyld: Library not loaded: libggml-metal.dylib"},
		},
	}
	stateLine := s.engineStateLine(eng)
	wantReason := l10n.TRf("engine.detail.unverified_reason", "reason", human("engine_version_query_failed"))
	if !strings.Contains(stateLine, wantReason) || !strings.Contains(stateLine, "libggml-metal.dylib") {
		t.Fatalf("unexpected engineStateLine: %q", stateLine)
	}
	tt := testUI(s.view, 1280, 960)
	tt.Frame()
	requireFind(t, tt, stateLine)
}

func TestRestartRunningServiceBindsFailurePageToOriginAcrossStopAndStart(t *testing.T) {
	t.Cleanup(l10n.SetTestLocale(l10n.LanguageZhHans))
	req := core.StandaloneStartRequest{Model: "Qwen3-8B-Q4_K_M.gguf", Engine: "llama-cpp", ContextSize: 8192}

	t.Run("local stop failure", func(t *testing.T) {
		ws := filepath.Join(t.TempDir(), "ws")
		writeTestFile(t, filepath.Join(ws, "engine-owners", "svc-stop-fail.json"), []byte("{corrupt"))
		svc, _ := newTestService(t, core.UserSettings{WorkspaceRoot: &ws}, nil)
		s := readyState("services")
		s.ctx, s.service = context.Background(), svc
		s.managedServices = []core.EngineState{runningStandaloneSvc("svc-stop-fail", "Qwen3-8B-Q4_K_M.gguf", "llama-cpp", "", 0, 0)}
		drain := withWindowUpdates(s, 4)

		s.launchOrRestartService(req, "svc-stop-fail")
		s.selected = "reports"
		drain(t, 1)
		if s.failure == nil || s.failurePage != "services" {
			t.Fatalf("got failure=%+v failurePage=%q, want services", s.failure, s.failurePage)
		}
	})

	t.Run("local stop succeeds then start fails", func(t *testing.T) {
		svc, _ := newTestService(t, core.UserSettings{}, nil)
		s := readyState("services")
		s.ctx, s.service = context.Background(), svc
		s.managedServices = []core.EngineState{runningStandaloneSvc("svc-restart-start-fail", "Qwen3-8B-Q4_K_M.gguf", "llama-cpp", "", 0, 0)}
		drain := withWindowUpdates(s, 4)

		s.launchOrRestartService(req, "")
		s.selected = "reports"
		drain(t, 2)
		if s.failure == nil || s.failurePage != "services" {
			t.Fatalf("got failure=%+v failurePage=%q, want services", s.failure, s.failurePage)
		}
	})

	t.Run("remote restart stop and start failures", func(t *testing.T) {
		for _, failAtStop := range []bool{true, false} {
			s := readyState("services")
			s.ctx, s.nodes.activeID = context.Background(), "node-1"
			s.nodes.snapshots = []core.NodeSnapshot{{
				Record:   core.NodeRecord{NodeID: "node-1", DisplayName: "Remote"},
				Online:   true,
				Services: []core.EngineState{runningStandaloneSvc("remote-svc-1", "Qwen3-8B-Q4_K_M.gguf", "llama-cpp", "", 0, 0)},
			}}
			drain := withWindowUpdates(s, 4)
			s.nodes.stopTargetServiceFn = func(context.Context, string, string) (core.EngineState, *core.ApiError) {
				if failAtStop {
					return core.EngineState{}, core.Err("service_stop_timeout")
				}
				return core.EngineState{State: "stopped"}, nil
			}
			s.nodes.startTargetServiceFn = func(context.Context, string, core.StandaloneStartRequest) (core.EngineState, *core.ApiError) {
				return core.EngineState{}, core.Err("engine_start_failed")
			}

			s.launchOrRestartService(req, "")
			s.selected = "reports"
			steps := 2
			if failAtStop {
				steps = 1
			}
			drain(t, steps)
			if s.failure == nil || s.failurePage != "services" {
				t.Fatalf("remote failAtStop=%v: got failure=%+v failurePage=%q, want services", failAtStop, s.failure, s.failurePage)
			}
		}
	})

	t.Run("remote restart keeps original target node across node switch", func(t *testing.T) {
		s := readyState("services")
		s.ctx, s.nodes.activeID = context.Background(), "node-a"
		s.nodes.snapshots = []core.NodeSnapshot{
			{
				Record:   core.NodeRecord{NodeID: "node-a", DisplayName: "Node A"},
				Online:   true,
				Services: []core.EngineState{runningStandaloneSvc("svc-a", "Qwen3-8B-Q4_K_M.gguf", "llama-cpp", "", 0, 0)},
			},
			{
				Record: core.NodeRecord{NodeID: "node-b", DisplayName: "Node B"},
				Online: true,
			},
		}
		drain := withWindowUpdates(s, 4)
		stopGate := make(chan struct{})
		var stoppedNode, startedNode string
		s.nodes.stopTargetServiceFn = func(_ context.Context, nodeID, _ string) (core.EngineState, *core.ApiError) {
			stoppedNode = nodeID
			<-stopGate
			return core.EngineState{State: "stopped"}, nil
		}
		s.nodes.startTargetServiceFn = func(_ context.Context, nodeID string, _ core.StandaloneStartRequest) (core.EngineState, *core.ApiError) {
			startedNode = nodeID
			return core.EngineState{ServiceID: "svc-a-2", State: "running"}, nil
		}

		s.launchOrRestartService(req, "svc-a")
		s.nodes.activeID = "node-b"
		close(stopGate)
		drain(t, 2)
		if stoppedNode != "node-a" || startedNode != "node-a" {
			t.Fatalf("expected restart stop/start on node-a, got stop=%q start=%q", stoppedNode, startedNode)
		}
	})
}
