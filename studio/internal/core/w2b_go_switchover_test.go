package core

import (
	"context"
	"inferyard/internal/engines"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func newNoCLIW2bService(t *testing.T, ws string) (*Service, context.CancelFunc) {
	t.Helper()
	missingCLI := filepath.Join(t.TempDir(), "missing-inferyard")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := New(ctx, Options{
		SettingsPath:  filepath.Join(t.TempDir(), "settings.json"),
		HostStatePath: filepath.Join(t.TempDir(), "host.json"),
		Execute: func(_ context.Context, bin string, _ ...string) (inferyard.Execution, error) {
			panic("unexpected CLI execution in pure-Go W2b path: " + bin)
		},
	})
	must(t, err)
	t.Cleanup(func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = s.ShutdownWithOptions(shutCtx, true)
	})
	s.mu.Lock()
	s.settings.InferyardPath = ptr(missingCLI)
	s.settings.WorkspaceRoot = ptr(ws)
	s.mu.Unlock()
	if p := s.probe(s.userSettings()); p.Status != "not_found" {
		t.Fatalf("expected not_found CLI probe, got %+v", p)
	}
	return s, cancel
}

func TestRefreshAssetsSucceedsAndMapsErrorsWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	modelDir := filepath.Join(ws, "models", "demo-hf")
	mustWriteFile(t, filepath.Join(modelDir, "config.json"), []byte(`{"architectures":["LlamaForCausalLM"],"max_position_embeddings":8192}`), 0o644)
	mustWriteFile(t, filepath.Join(modelDir, "tokenizer.json"), []byte(`{}`), 0o644)
	mustWriteFile(t, filepath.Join(modelDir, "chat_template.jinja"), []byte(`{{ messages }}`), 0o644)
	mustWriteFile(t, filepath.Join(modelDir, "model.safetensors"), []byte("weights"), 0o644)

	s, _ := newNoCLIW2bService(t, ws)
	_, unsub, cursor := s.Bus.Subscribe()
	defer unsub()

	mustAPI(t, s.RefreshAssets())
	wait(t, func() bool { return !s.Assets().AssetsRefreshing && s.Assets().CapturedAt != nil })
	st := s.Assets()
	if st.AssetsError != nil || st.Parsed == nil || len(st.Parsed.Models) != 1 || !st.Parsed.Models[0].Available {
		t.Fatalf("unexpected assets state without CLI: %+v", st)
	}
	events, _, _ := s.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == "assets.updated" }) {
		t.Fatalf("expected assets.updated event, got %+v", events)
	}

	t.Cleanup(SetTestScanAssets(func(_ context.Context, _ platforms.ScanAssetsOptions) (*platforms.AssetScanExecution, error) {
		return &platforms.AssetScanExecution{
			ExitCode: inferyard.ExitToolError, Status: "error", Completeness: "incomplete",
			Limitations: []string{"io_error"}, ErrReason: "io_error",
		}, nil
	}))
	mustAPI(t, s.RefreshAssets())
	wait(t, func() bool { return !s.Assets().AssetsRefreshing && s.Assets().AssetsError != nil })
	errSt := s.Assets().AssetsError
	if errSt == nil || errSt.Code != "cli_error" || !slices.Equal(errSt.Limitations, []string{"io_error"}) {
		t.Fatalf("expected cli_error/io_error without cli_outdated, got %+v", errSt)
	}
}

func TestDiscoverSucceedsAndHonorsCancelWithoutCLI(t *testing.T) {
	s, _ := newNoCLIW2bService(t, t.TempDir())
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Discover(cCtx); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled on pre-cancelled context, got %+v", err)
	}

	t.Cleanup(SetTestDiscoverServices(func(_ context.Context) (*platforms.ServiceDiscoveryExecution, error) {
		return &platforms.ServiceDiscoveryExecution{
			ExitCode: 0, Status: "discovered", Completeness: "complete", Limitations: []string{},
			Details: map[string]any{
				"model_requests_sent": 0,
				"services": []map[string]any{
					discoveredServiceRow(10, "magpie", 100, "http://127.0.0.1:3425", "2xx", []string{"skip"}, nil),
					discoveredServiceRow(20, "llama-server", 200, "http://127.0.0.1:48857", "2xx", []string{"qwen3"}, nil),
				},
			},
		}, nil
	}))
	got, apiErr := s.Discover(context.Background())
	mustAPI(t, apiErr)
	if got.Status != "discovered" || len(got.Services) != 1 || got.Services[0].ProcessName != "llama-server" {
		t.Fatalf("unexpected Discover result without CLI: %+v", got)
	}
}

func TestDetectLocalEnginesSucceedsAndHonorsCancelWithoutCLI(t *testing.T) {
	s, _ := newNoCLIW2bService(t, t.TempDir())
	res, apiErr := s.DetectLocalEngines(context.Background())
	mustAPI(t, apiErr)
	if res.Definition != inferyard.LocalEngineDetectDefinition || res.ModelRequestsSent != 0 {
		t.Fatalf("unexpected DetectLocalEngines result: %+v", res)
	}

	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.DetectLocalEngines(cCtx); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled DetectLocalEngines error, got %+v", err)
	}

	okExec := &engines.DetectExecution{
		ExitCode: 0, Status: "detected", Completeness: "complete", Limitations: []string{},
		Details: map[string]any{
			"definition": inferyard.LocalEngineDetectDefinition, "candidates": []any{}, "model_requests_sent": 0,
		},
	}
	expiredCmdCtx, expiredCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expiredCancel()
	if _, err := parseDetectLocalEnginesResult(context.Background(), expiredCmdCtx, okExec); err == nil || err.Code != "engine_detect_error" {
		t.Fatalf("expected engine_detect_error when internal deadline expired, got %+v", err)
	}
	if _, err := parseDetectLocalEnginesResult(cCtx, cCtx, okExec); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled when caller context expired, got %+v", err)
	}
}

func TestInitRegisterAndVerifyLocalEngineWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	s, _ := newNoCLIW2bService(t, ws)
	exe := filepath.Join(t.TempDir(), "llama-server")
	mustWriteFile(t, exe, []byte("binary"), 0o755)

	settingsResp, apiErr := s.InitAndRegisterLocalEngine(context.Background(), InitLocalEngineRequest{
		Family: "llama-cpp", Executable: exe,
	})
	mustAPI(t, apiErr)
	if len(settingsResp.Settings.EngineInstallations) != 1 {
		t.Fatalf("expected 1 registered installation, got %+v", settingsResp.Settings.EngineInstallations)
	}
	instPath := settingsResp.Settings.EngineInstallations[0]

	_, apiErr = s.RegisterEngineInstallation(context.Background(), instPath)
	mustAPI(t, apiErr)

	_, unsub, cursor := s.Bus.Subscribe()
	defer unsub()
	s.resetEngineChecks()
	s.VerifyEngines()
	wait(t, func() bool {
		ov := s.EngineChecks()
		if !ov.Supported || ov.Checking != 0 || len(ov.Engines) == 0 {
			return false
		}
		for _, el := range ov.Engines {
			if el.State == EngineCheckEligible && el.Family == "llama-cpp" && el.VerificationScope == "installation_runtime_closure_only" {
				return true
			}
		}
		return false
	})
	events, _, _ := s.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == "engine.check" }) {
		t.Fatalf("expected engine.check event without CLI, got %+v", events)
	}
}

func TestInitManagedEngineInstallationAcceptsCanonicalizedSymlinkOutPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}
	root := t.TempDir()
	realDir := filepath.Join(root, "real-install")
	venvDir := filepath.Join(realDir, "venv")
	mustWriteFile(t, managedEnginePython(venvDir), []byte("python"), 0o755)
	linkDir := filepath.Join(root, "link-install")
	must(t, os.Symlink(realDir, linkDir))

	canonReal, err := canonical(realDir)
	must(t, err)
	canonInst := filepath.Join(canonReal, "installation.json")
	decl := map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1",
		"family": "vllm", "executable": managedEnginePython(venvDir),
		"working_directory": canonReal, "runtime_roots": []string{venvDir}, "environment": map[string]any{},
	}
	t.Cleanup(SetTestInitEngineInstallation(func(_ context.Context, opts engines.InitInstallationOptions) (*engines.InitInstallationExecution, error) {
		mustWriteJSON(t, canonInst, decl, 0o600)
		return &engines.InitInstallationExecution{
			ExitCode: 0, Status: "prepared", Completeness: "complete", Limitations: []string{},
			Details: map[string]any{
				"definition": inferyard.LocalEngineInitDefinition, "out": canonInst,
				"family": "vllm", "installation": decl, "verified": true, "model_requests_sent": 0,
			},
		}, nil
	}))
	t.Cleanup(SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return mockEngineCheckExecution("vllm", nil), nil
	}))

	s, _ := newNoCLIW2bService(t, t.TempDir())
	gotPath, apiErr := s.initManagedEngineInstallation(context.Background(), "vllm", linkDir, venvDir)
	mustAPI(t, apiErr)
	if !sameInstallationOutPath(gotPath, canonInst) {
		t.Fatalf("expected canonicalized installation path match: got=%q want=%q", gotPath, canonInst)
	}
}
