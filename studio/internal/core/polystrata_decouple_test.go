package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

func TestMatchPolystrataPrebuiltAssetAcrossPlatforms(t *testing.T) {
	assets := []remoteReleaseAsset{
		{Name: "strata-poly-macos-arm64-6a6e023b.tar.gz", URL: "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/strata-poly-macos-arm64-6a6e023b.tar.gz", Bytes: 1441687},
		{Name: "strata-poly-linux-x64-cuda13-6a6e023b.tar.gz", URL: "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/strata-poly-linux-x64-cuda13-6a6e023b.tar.gz", Bytes: 82305302},
		{Name: "strata-poly-linux-x64-hip-rdna3-798eb331.tar.gz", URL: "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/strata-poly-linux-x64-hip-rdna3-798eb331.tar.gz", Bytes: 227251789},
		{Name: "strata-poly-windows-x64-6a6e023b.zip", URL: "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/strata-poly-windows-x64-6a6e023b.zip", Bytes: 82163730},
		{Name: "strata-poly-windows-x64-hip-rdna3-798eb331.zip", URL: "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/strata-poly-windows-x64-hip-rdna3-798eb331.zip", Bytes: 205584305},
	}

	if got, ok := matchPolystrataPrebuiltAsset(assets, "darwin/arm64", "metal"); !ok || got.Name != "strata-poly-macos-arm64-6a6e023b.tar.gz" {
		t.Fatalf("darwin/arm64 match = (%+v, %v)", got, ok)
	}
	if got, ok := matchPolystrataPrebuiltAsset(assets, "linux/amd64", "cuda"); !ok || got.Name != "strata-poly-linux-x64-cuda13-6a6e023b.tar.gz" {
		t.Fatalf("linux/amd64 cuda match = (%+v, %v)", got, ok)
	}
	if got, ok := matchPolystrataPrebuiltAsset(assets, "windows/amd64", "auto"); !ok || got.Name != "strata-poly-windows-x64-6a6e023b.zip" {
		t.Fatalf("windows/amd64 match = (%+v, %v)", got, ok)
	}
	if _, ok := matchPolystrataPrebuiltAsset(assets, "linux/amd64", "hip"); ok {
		t.Fatalf("hip backend must not blindly pick an rdna asset without arch detection")
	}
}

func TestPolystrataModelAcquireAutoChainsEngineAndSupportsRetry(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	modelsRoot := filepath.Join(ws, "models")
	dataDir := filepath.Join(modelsRoot, "polystrata-data")
	mustMkdir(t, ws, modelsRoot)

	var mu sync.Mutex
	var calls [][]string
	modelAttempts := 0

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s *Service
	var err error
	s, err = New(ctx, Options{
		SettingsPath:  filepath.Join(base, "settings.json"),
		HostStatePath: filepath.Join(base, "host.json"),
		Execute: func(ctx context.Context, bin string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "check" {
				payload, _ := json.Marshal(map[string]any{
					"command": "engine check", "status": "checked", "completeness": "complete",
					"run_id": nil, "evidence_dir": nil, "limitations": []string{},
					"details": map[string]any{
						"definition": "local-engine-check.v2", "eligible": true, "reason": nil, "family": "polystrata",
						"declaration_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"verification_scope": "installation_runtime_closure_only",
						"model_requests_sent": 0, "ready_to_run": false,
					},
				})
				return inferyard.Execution{ExitCode: 0, Stdout: payload}, nil
			}
			return assetTestExec(ctx, bin, args...)
		},
		ExecStream: func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			mu.Lock()
			calls = append(calls, append([]string(nil), args...))
			mu.Unlock()
			if len(args) >= 2 && args[0] == "engine" && args[1] == "prepare-polystrata" {
				outDir := ""
				if idx := slices.Index(args, "--out"); idx >= 0 && idx+1 < len(args) {
					outDir = args[idx+1]
				}
				instPath := setupPolystrataV0220InstallFixture(t, outDir, dataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
				payload, _ := json.Marshal(map[string]any{
					"command": "engine prepare-polystrata", "status": "complete", "completeness": "complete",
					"details": map[string]any{"installation_path": instPath, "engine_only": true},
				})
				return inferyard.Execution{ExitCode: 0, Stdout: payload}, nil
			}
			if len(args) >= 2 && args[0] == "model" && args[1] == "acquire-polystrata" {
				mu.Lock()
				modelAttempts++
				attempt := modelAttempts
				mu.Unlock()
				if attempt == 1 {
					return inferyard.Execution{
						ExitCode: 2,
						Stdout:   []byte(`{"command":"model acquire-polystrata","status":"blocked","completeness":"incomplete","run_id":null,"evidence_dir":null,"limitations":["polystrata_setup_failed"],"details":{"detail":"mirror 503","log_path":"/nonexistent/missing.log"}}`),
					}, nil
				}
				cfgPath := filepath.Join(dataDir, "strata-q2_0.json")
				mustWriteFile(t, cfgPath, []byte(`{"exe":"/bin/true","args":[]}`), 0o600)
				logPath := filepath.Join(dataDir, ".inferyard-model-qwen-q2_0.log")
				mustWriteFile(t, logPath, []byte("ok\n"), 0o600)
				instIdx := slices.Index(args, "--installation")
				instPath := ""
				if instIdx >= 0 && instIdx+1 < len(args) {
					instPath = args[instIdx+1]
				}
				payload, _ := json.Marshal(map[string]any{
					"command": "model acquire-polystrata", "status": "acquired", "completeness": "complete",
					"details": map[string]any{
						"installation_path": instPath,
						"model_config_path": cfgPath,
						"log_path":          logPath,
					},
				})
				return inferyard.Execution{ExitCode: 0, Stdout: payload}, nil
			}
			return inferyard.Execution{ExitCode: 1}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())

	s.settingsMu.Lock()
	s.settings.InferyardPath = ptr(os.Args[0])
	s.settings.WorkspaceRoot = ptr(ws)
	s.settingsMu.Unlock()

	// Calling CreatePolystrataModelAcquire with no PolyStrata engine installed chains engine-only -> model acquire.
	firstTask, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{
		CatalogID:   "polystrata-qwen38-q2-0",
		Title:       "Qwen3.8-Flash-Next (Q2_0)",
		Family:      "qwen",
		Model:       "Q2_0",
		Context:     32768,
		ModelSource: "modelscope",
		TotalBytes:  66400000000,
	})
	if apiErr != nil {
		t.Fatalf("CreatePolystrataModelAcquire failed: %+v", apiErr)
	}
	if firstTask.Kind != "polystrata" {
		t.Fatalf("expected chained pure-engine polystrata task first, got %q", firstTask.Kind)
	}

	var failedModelTaskID string
	wait(t, func() bool {
		for _, d := range s.Downloads() {
			if d.Kind == "polystrata_model" && d.State == "failed" {
				if d.LogPath != nil {
					t.Fatalf("nonexistent log_path must be cleared on failed model acquire, got %q", *d.LogPath)
				}
				if d.Error == nil || d.Error.Details == nil || d.Error.Details["detail"] != "mirror 503" {
					t.Fatalf("expected mirror 503 detail on failed model acquire, got %+v", d.Error)
				}
				failedModelTaskID = d.TaskId
				return true
			}
		}
		return false
	})

	retried, apiErr := s.RetryDownload(failedModelTaskID)
	if apiErr != nil {
		t.Fatalf("RetryDownload(polystrata_model) failed: %+v", apiErr)
	}
	if retried.Kind != "polystrata_model" {
		t.Fatalf("expected polystrata_model on retry, got %q", retried.Kind)
	}
	wait(t, func() bool {
		for _, d := range s.Downloads() {
			if d.TaskId == retried.TaskId && d.State == "done" {
				return d.ModelConfigPath != nil && filepath.Base(*d.ModelConfigPath) == "strata-q2_0.json"
			}
		}
		return false
	})

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("expected 3 CLI calls (engine-only + 2 model acquire), got %d: %v", len(calls), calls)
	}
	if !slices.Contains(calls[0], "--engine-only") || slices.Contains(calls[0], "--family") {
		t.Fatalf("expected first call to be pure engine-only, got %v", calls[0])
	}
	if calls[1][0] != "model" || calls[1][1] != "acquire-polystrata" || !slices.Contains(calls[1], "--installation") {
		t.Fatalf("expected second call to be model acquire-polystrata, got %v", calls[1])
	}
}

func TestPolystrataHIPDoesNotAutoFillMismatchedPrebuilt(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	modelsRoot := filepath.Join(ws, "models")
	mustMkdir(t, ws, modelsRoot)

	var mu sync.Mutex
	var calls [][]string

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s *Service
	var err error
	s, err = New(ctx, Options{
		SettingsPath:  filepath.Join(base, "settings.json"),
		HostStatePath: filepath.Join(base, "host.json"),
		Execute:       assetTestExec,
		ExecStream: func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			mu.Lock()
			calls = append(calls, append([]string(nil), args...))
			mu.Unlock()
			return inferyard.Execution{
				ExitCode: 2,
				Stdout:   []byte(`{"command":"engine prepare-polystrata","status":"blocked","completeness":"incomplete","run_id":null,"evidence_dir":null,"limitations":["polystrata_preflight_blocked"],"details":{}}`),
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())

	s.settingsMu.Lock()
	s.settings.InferyardPath = ptr(os.Args[0])
	s.settings.WorkspaceRoot = ptr(ws)
	s.settingsMu.Unlock()

	if _, apiErr := s.CreatePolystrataSetup(PolystrataSetupRequest{
		EngineOnly: true,
		Backend:    "hip",
	}); apiErr == nil || apiErr.Code != "engine_update_manual_required" {
		t.Fatalf("expected hip engine-only without explicit prebuilt to require manual selection, got %+v", apiErr)
	}

	task, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{
		Family:      "qwen36",
		Model:       "UD-Q4_K_M",
		Backend:     "hip",
		ModelSource: "modelscope",
	})
	if apiErr != nil {
		t.Fatalf("CreatePolystrataModelAcquire(hip) fallback failed: %+v", apiErr)
	}
	wait(t, func() bool {
		for _, d := range s.Downloads() {
			if d.TaskId == task.TaskId && d.State == "failed" {
				return true
			}
		}
		return false
	})

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("expected 1 CLI call, got %d: %v", len(calls), calls)
	}
	if slices.Contains(calls[0], "--engine-only") || slices.Contains(calls[0], "--prebuilt-source") {
		t.Fatalf("expected hip fallback to run combined setup without mismatched prebuilt, got %v", calls[0])
	}
	if !slices.Contains(calls[0], "--family") || !slices.Contains(calls[0], "qwen36") {
		t.Fatalf("expected hip fallback to pass --family qwen36, got %v", calls[0])
	}
}

func TestPolystrataUpgradeRequiresSHA256AndStaleCacheTriggersRefresh(t *testing.T) {
	info := EngineUpdateInfo{
		Family:      "polystrata",
		HasUpdate:   true,
		DownloadURL: "https://github.com/simplexai-labs/PolyStrata/archive/refs/tags/v0.2.20-poly.9.tar.gz",
		PrebuiltURL: "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/strata-poly-macos-arm64-6a6e023b.tar.gz",
	}
	if action, _ := resolveEngineUpdateAction(info, registryEntry{}, true, "darwin/arm64", false); action != EngineUpdateActionDrawer {
		t.Fatalf("expected EngineUpdateActionDrawer when PrebuiltSHA256 missing, got %q", action)
	}
	info.PrebuiltSHA256 = "8d71039a152699770d402d32f94925a0b9e00d50479c92689f3ed8d9ff5505b5"
	if action, _ := resolveEngineUpdateAction(info, registryEntry{}, true, "darwin/arm64", false); action != EngineUpdateActionManaged {
		t.Fatalf("expected EngineUpdateActionManaged when PrebuiltSHA256 valid, got %q", action)
	}
	staleRel := remoteEngineRelease{
		Family:  "polystrata",
		Version: "v0.2.20-poly.9",
		Assets:  []remoteReleaseAsset{{Name: "strata-poly-macos-arm64-6a6e023b.tar.gz", URL: info.PrebuiltURL}},
	}
	if remotePolystrataHasPrebuiltDigest(staleRel, "darwin/arm64") {
		t.Fatal("stale v1 cache release without sha256 must not pass digest check")
	}
	staleRel.Assets[0].SHA256 = info.PrebuiltSHA256
	if !remotePolystrataHasPrebuiltDigest(staleRel, "darwin/arm64") {
		t.Fatal("release with valid sha256 must pass digest check")
	}
}

func TestPolystrataAMDHostWithEmptyBackendFallsBackToHIP(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	mustMkdir(t, ws, filepath.Join(ws, "models"))

	var mu sync.Mutex
	var calls [][]string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s *Service
	var err error
	s, err = New(ctx, Options{
		SettingsPath:  filepath.Join(base, "settings.json"),
		HostStatePath: filepath.Join(base, "host.json"),
		Execute:       assetTestExec,
		ExecStream: func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			mu.Lock()
			calls = append(calls, append([]string(nil), args...))
			mu.Unlock()
			return inferyard.Execution{
				ExitCode: 2,
				Stdout:   []byte(`{"command":"engine prepare-polystrata","status":"blocked","completeness":"incomplete","run_id":null,"evidence_dir":null,"limitations":["polystrata_preflight_blocked"],"details":{}}`),
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())

	s.settingsMu.Lock()
	s.settings.InferyardPath = ptr(os.Args[0])
	s.settings.WorkspaceRoot = ptr(ws)
	s.settingsMu.Unlock()
	s.mu.Lock()
	s.device.Snapshot = json.RawMessage(`{
		"starter_recommendation": {"definition": "starter-recommendation.v1", "status": "blocked", "reason": "multiple_model_roots_unselected"},
		"hardware": {"platform": "Linux", "gpu": {"status": "observed", "source": "sysfs_drm", "devices": [{"vendor": "amd", "name": "Radeon RX 7900 XTX"}]}}
	}`)
	s.mu.Unlock()

	if _, apiErr := s.CreatePolystrataSetup(PolystrataSetupRequest{EngineOnly: true}); apiErr == nil || apiErr.Code != "engine_update_manual_required" {
		t.Fatalf("expected AMD-only host engine-only without explicit prebuilt to require manual selection, got %+v", apiErr)
	}

	task, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{
		Family: "qwen", Model: "Q2_0", ModelSource: "modelscope",
	})
	if apiErr != nil {
		t.Fatalf("CreatePolystrataModelAcquire on AMD host failed: %+v", apiErr)
	}
	wait(t, func() bool {
		for _, d := range s.Downloads() {
			if d.TaskId == task.TaskId && d.State == "failed" {
				return true
			}
		}
		return false
	})
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || slices.Contains(calls[0], "--engine-only") || !slices.Contains(calls[0], "hip") {
		t.Fatalf("expected AMD-only Models download to route to combined --backend hip, got %v", calls)
	}
}

func TestPolystrataMutualExclusionFollowUpConflictAndFailureVisibility(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	modelsRoot := filepath.Join(ws, "models")
	dataDir := filepath.Join(modelsRoot, "polystrata-data")
	mustMkdir(t, ws, modelsRoot)

	releaseEngine := make(chan struct{})
	releaseModel := make(chan struct{})
	var failModelProbe atomic.Bool

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var s *Service
	var err error
	s, err = New(ctx, Options{
		SettingsPath:  filepath.Join(base, "settings.json"),
		HostStatePath: filepath.Join(base, "host.json"),
		Execute: func(ctx context.Context, bin string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "check" {
				if failModelProbe.CompareAndSwap(true, false) {
					// RegisterEngineInstallation succeeds, then chained CreatePolystrataModelAcquire hits missing CLI probe.
					s.settingsMu.Lock()
					s.settings.InferyardPath = ptr(filepath.Join(base, "missing-cli-binary"))
					s.settingsMu.Unlock()
				}
				payload, _ := json.Marshal(map[string]any{
					"command": "engine check", "status": "checked", "completeness": "complete",
					"run_id": nil, "evidence_dir": nil, "limitations": []string{},
					"details": map[string]any{
						"definition": "local-engine-check.v2", "eligible": true, "reason": nil, "family": "polystrata",
						"declaration_sha256":  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"verification_scope":  "installation_runtime_closure_only",
						"model_requests_sent": 0, "ready_to_run": false,
					},
				})
				return inferyard.Execution{ExitCode: 0, Stdout: payload}, nil
			}
			return assetTestExec(ctx, bin, args...)
		},
		ExecStream: func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "prepare-polystrata" {
				<-releaseEngine
				outDir := args[slices.Index(args, "--out")+1]
				instPath := setupPolystrataV0220InstallFixture(t, outDir, dataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
				payload, _ := json.Marshal(map[string]any{
					"command": "engine prepare-polystrata", "status": "complete", "completeness": "complete",
					"details": map[string]any{"installation_path": instPath, "engine_only": true},
				})
				return inferyard.Execution{ExitCode: 0, Stdout: payload}, nil
			}
			<-releaseModel
			return inferyard.Execution{ExitCode: 2, Stdout: []byte(`{"command":"model acquire-polystrata","status":"blocked","completeness":"incomplete","limitations":["polystrata_setup_failed"],"details":{}}`)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())

	s.settingsMu.Lock()
	s.settings.InferyardPath = ptr(os.Args[0])
	s.settings.WorkspaceRoot = ptr(ws)
	s.settingsMu.Unlock()

	// 1. Start Q2_0 with no engine -> starts pure-engine with followUpModel=Q2_0.
	failModelProbe.Store(true)
	t1, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "Q2_0"})
	if apiErr != nil || t1.Kind != "polystrata" || t1.RequestedSourceUrl != "polystrata://qwen/Q2_0" {
		t.Fatalf("unexpected first task: %+v err=%+v", t1, apiErr)
	}
	// Clicking a DIFFERENT model while engine setup has a pending followUp must conflict, not drop silently.
	if _, conflictErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "IQ3_XXS"}); conflictErr == nil || conflictErr.Code != "conflict" || conflictErr.Details["reason"] != "polystrata_setup_active" {
		t.Fatalf("expected polystrata_setup_active conflict for distinct 2nd model during engine setup, got %+v", conflictErr)
	}
	// Clicking the SAME model deduplicates cleanly.
	if dup, dupErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "Q2_0"}); dupErr != nil || dup.TaskId != t1.TaskId {
		t.Fatalf("expected same model to deduplicate to %s, got %+v err=%+v", t1.TaskId, dup, dupErr)
	}
	close(releaseEngine)

	// Chained CreatePolystrataModelAcquire fails probe -> must surface a visible, retryable failed polystrata_model task!
	var failedChainedID string
	wait(t, func() bool {
		for _, d := range s.Downloads() {
			if d.Kind == "polystrata_model" && d.State == "failed" && d.Error != nil {
				failedChainedID = d.TaskId
				return true
			}
		}
		return false
	})

	// 2. Restore CLI path, retry the failed model task -> while active, engine setup & dir cleanup must be blocked!
	s.settingsMu.Lock()
	s.settings.InferyardPath = ptr(os.Args[0])
	s.settingsMu.Unlock()
	activeModel, apiErr := s.RetryDownload(failedChainedID)
	if apiErr != nil || activeModel.Kind != "polystrata_model" {
		t.Fatalf("RetryDownload(failed chained model) failed: %+v err=%+v", activeModel, apiErr)
	}
	if _, busyErr := s.CreatePolystrataSetup(PolystrataSetupRequest{EngineOnly: true}); busyErr == nil || busyErr.Code != "conflict" || busyErr.Details["reason"] != "polystrata_setup_active" {
		t.Fatalf("expected engine setup blocked while polystrata_model is active, got %+v", busyErr)
	}
	s.mu.Lock()
	inUse := activeModel.InstallationPath != nil && s.isEngineDirInUseLocked(filepath.Dir(*activeModel.InstallationPath))
	s.mu.Unlock()
	if !inUse {
		t.Fatalf("expected isEngineDirInUseLocked to protect engine dir referenced by active polystrata_model")
	}
	close(releaseModel)
}
