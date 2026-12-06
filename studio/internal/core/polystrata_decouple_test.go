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

func newPolystrataTestEnv(t *testing.T, exec Executor, execStream func(context.Context, func(string), string, ...string) (inferyard.Execution, error)) (*Service, string, string, string) {
	t.Helper()
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	modelsRoot := filepath.Join(ws, "models")
	dataDir := filepath.Join(modelsRoot, "polystrata-data")
	mustMkdir(t, ws, modelsRoot)
	if exec == nil {
		exec = assetTestExec
	}
	s := newTestService(t, Options{
		SettingsPath: filepath.Join(base, "settings.json"), HostStatePath: filepath.Join(base, "host.json"),
		Execute: exec, ExecStream: execStream,
	})
	configureTestService(s, ws, os.Args[0])
	return s, base, ws, dataDir
}

func waitDownloadState(t *testing.T, s *Service, match func(DownloadTask) bool) DownloadTask {
	t.Helper()
	var found DownloadTask
	wait(t, func() bool {
		for _, d := range s.Downloads() {
			if match(d) {
				found = d
				return true
			}
		}
		return false
	})
	return found
}

func TestMatchPolystrataPrebuiltAssetAcrossPlatforms(t *testing.T) {
	base := "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.9/"
	assets := []remoteReleaseAsset{
		{Name: "strata-poly-macos-arm64-6a6e023b.tar.gz", URL: base + "strata-poly-macos-arm64-6a6e023b.tar.gz", Bytes: 1441687},
		{Name: "strata-poly-linux-x64-cuda13-6a6e023b.tar.gz", URL: base + "strata-poly-linux-x64-cuda13-6a6e023b.tar.gz", Bytes: 82305302},
		{Name: "strata-poly-linux-x64-hip-rdna3-798eb331.tar.gz", URL: base + "strata-poly-linux-x64-hip-rdna3-798eb331.tar.gz", Bytes: 227251789},
		{Name: "strata-poly-windows-x64-6a6e023b.zip", URL: base + "strata-poly-windows-x64-6a6e023b.zip", Bytes: 82163730},
		{Name: "strata-poly-windows-x64-hip-rdna3-798eb331.zip", URL: base + "strata-poly-windows-x64-hip-rdna3-798eb331.zip", Bytes: 205584305},
	}
	for _, tc := range []struct {
		platform, backend, want string
		ok                      bool
	}{
		{"darwin/arm64", "metal", "strata-poly-macos-arm64-6a6e023b.tar.gz", true},
		{"linux/amd64", "cuda", "strata-poly-linux-x64-cuda13-6a6e023b.tar.gz", true},
		{"windows/amd64", "auto", "strata-poly-windows-x64-6a6e023b.zip", true},
		{"linux/amd64", "hip", "", false},
	} {
		if got, ok := matchPolystrataPrebuiltAsset(assets, tc.platform, tc.backend); ok != tc.ok || (tc.ok && got.Name != tc.want) {
			t.Fatalf("%s/%s match = (%+v, %v), want (%q, %v)", tc.platform, tc.backend, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPolystrataModelAcquireAutoChainsEngineAndSupportsRetry(t *testing.T) {
	var mu sync.Mutex
	var calls [][]string
	var modelAttempts int
	var dataDir string

	s, _, _, dd := newPolystrataTestEnv(t,
		func(ctx context.Context, bin string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "check" {
				return mockEngineCheckExec("polystrata", nil), nil
			}
			return assetTestExec(ctx, bin, args...)
		},
		func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			mu.Lock()
			calls = append(calls, append([]string(nil), args...))
			mu.Unlock()
			if len(args) >= 2 && args[0] == "engine" && args[1] == "prepare-polystrata" {
				instPath := setupPolystrataV0220InstallFixture(t, argValue(args, "--out"), dataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
				return cliJSONExec(0, "engine prepare-polystrata", "complete", "complete", nil, map[string]any{"installation_path": instPath, "engine_only": true}), nil
			}
			if len(args) >= 2 && args[0] == "model" && args[1] == "acquire-polystrata" {
				mu.Lock()
				modelAttempts++
				attempt := modelAttempts
				mu.Unlock()
				if attempt == 1 {
					return cliJSONExec(2, "model acquire-polystrata", "blocked", "incomplete", []string{"polystrata_setup_failed"}, map[string]any{"detail": "mirror 503", "log_path": "/nonexistent/missing.log"}), nil
				}
				cfgPath := filepath.Join(dataDir, "strata-q2_0.json")
				logPath := filepath.Join(dataDir, ".inferyard-model-qwen-q2_0.log")
				mustWriteFile(t, cfgPath, []byte(`{"exe":"/bin/true","args":[]}`), 0o600)
				mustWriteFile(t, logPath, []byte("ok\n"), 0o600)
				return cliJSONExec(0, "model acquire-polystrata", "acquired", "complete", nil, map[string]any{
					"installation_path": argValue(args, "--installation"), "model_config_path": cfgPath, "log_path": logPath,
				}), nil
			}
			return inferyard.Execution{ExitCode: 1}, nil
		},
	)
	dataDir = dd

	firstTask, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{
		CatalogID: "polystrata-qwen38-q2-0", Title: "Qwen3.8-Flash-Next (Q2_0)",
		Family: "qwen", Model: "Q2_0", Context: 32768, ModelSource: "modelscope", TotalBytes: 66400000000,
	})
	mustAPI(t, apiErr)
	if firstTask.Kind != "polystrata" {
		t.Fatalf("expected chained pure-engine polystrata task first, got %q", firstTask.Kind)
	}

	failed := waitDownloadState(t, s, func(d DownloadTask) bool { return d.Kind == "polystrata_model" && d.State == "failed" })
	if failed.LogPath != nil {
		t.Fatalf("nonexistent log_path must be cleared on failed model acquire, got %q", *failed.LogPath)
	}
	if failed.Error == nil || failed.Error.Details == nil || failed.Error.Details["detail"] != "mirror 503" {
		t.Fatalf("expected mirror 503 detail on failed model acquire, got %+v", failed.Error)
	}

	retried, apiErr := s.RetryDownload(failed.TaskId)
	mustAPI(t, apiErr)
	if retried.Kind != "polystrata_model" {
		t.Fatalf("expected polystrata_model on retry, got %q", retried.Kind)
	}
	waitDownloadState(t, s, func(d DownloadTask) bool {
		return d.TaskId == retried.TaskId && d.State == "done" && d.ModelConfigPath != nil && filepath.Base(*d.ModelConfigPath) == "strata-q2_0.json"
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
	var mu sync.Mutex
	var calls [][]string
	s, _, _, _ := newPolystrataTestEnv(t, nil, func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		return cliJSONExec(2, "engine prepare-polystrata", "blocked", "incomplete", []string{"polystrata_preflight_blocked"}, map[string]any{}), nil
	})

	if _, apiErr := s.CreatePolystrataSetup(PolystrataSetupRequest{EngineOnly: true, Backend: "hip"}); apiErr == nil || apiErr.Code != "engine_update_manual_required" {
		t.Fatalf("expected hip engine-only without explicit prebuilt to require manual selection, got %+v", apiErr)
	}
	task, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen36", Model: "UD-Q4_K_M", Backend: "hip", ModelSource: "modelscope"})
	mustAPI(t, apiErr)
	waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == task.TaskId && d.State == "failed" })

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || slices.Contains(calls[0], "--engine-only") || slices.Contains(calls[0], "--prebuilt-source") || !slices.Contains(calls[0], "--family") || !slices.Contains(calls[0], "qwen36") {
		t.Fatalf("expected hip fallback to run combined setup with --family qwen36, got %v", calls)
	}
}

func TestPolystrataUpgradeRequiresSHA256AndStaleCacheTriggersRefresh(t *testing.T) {
	info := EngineUpdateInfo{
		Family: "polystrata", HasUpdate: true,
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
		Family: "polystrata", Version: "v0.2.20-poly.9",
		Assets: []remoteReleaseAsset{{Name: "strata-poly-macos-arm64-6a6e023b.tar.gz", URL: info.PrebuiltURL}},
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
	var mu sync.Mutex
	var calls [][]string
	s, _, _, _ := newPolystrataTestEnv(t, nil, func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		return cliJSONExec(2, "engine prepare-polystrata", "blocked", "incomplete", []string{"polystrata_preflight_blocked"}, map[string]any{}), nil
	})
	s.mu.Lock()
	s.device.Snapshot = json.RawMessage(`{"starter_recommendation":{"definition":"starter-recommendation.v1","status":"blocked","reason":"multiple_model_roots_unselected"},"hardware":{"platform":"Linux","gpu":{"status":"observed","source":"sysfs_drm","devices":[{"vendor":"amd","name":"Radeon RX 7900 XTX"}]}}}`)
	s.mu.Unlock()

	if _, apiErr := s.CreatePolystrataSetup(PolystrataSetupRequest{EngineOnly: true}); apiErr == nil || apiErr.Code != "engine_update_manual_required" {
		t.Fatalf("expected AMD-only host engine-only without explicit prebuilt to require manual selection, got %+v", apiErr)
	}
	task, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "Q2_0", ModelSource: "modelscope"})
	mustAPI(t, apiErr)
	waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == task.TaskId && d.State == "failed" })

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || slices.Contains(calls[0], "--engine-only") || !slices.Contains(calls[0], "hip") {
		t.Fatalf("expected AMD-only Models download to route to combined --backend hip, got %v", calls)
	}
}

func TestPolystrataMutualExclusionFollowUpConflictAndFailureVisibility(t *testing.T) {
	releaseEngine, releaseModel := make(chan struct{}), make(chan struct{})
	var failModelProbe atomic.Bool
	var s *Service
	var base, dataDir string

	s, base, _, dataDir = newPolystrataTestEnv(t,
		func(ctx context.Context, bin string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "check" {
				if failModelProbe.CompareAndSwap(true, false) {
					configureTestService(s, "", filepath.Join(base, "missing-cli-binary"))
				}
				return mockEngineCheckExec("polystrata", nil), nil
			}
			return assetTestExec(ctx, bin, args...)
		},
		func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "prepare-polystrata" {
				<-releaseEngine
				instPath := setupPolystrataV0220InstallFixture(t, argValue(args, "--out"), dataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
				return cliJSONExec(0, "engine prepare-polystrata", "complete", "complete", nil, map[string]any{"installation_path": instPath, "engine_only": true}), nil
			}
			<-releaseModel
			return cliJSONExec(2, "model acquire-polystrata", "blocked", "incomplete", []string{"polystrata_setup_failed"}, map[string]any{}), nil
		},
	)

	failModelProbe.Store(true)
	t1, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "Q2_0"})
	if apiErr != nil || t1.Kind != "polystrata" || t1.RequestedSourceUrl != "polystrata://qwen/Q2_0" {
		t.Fatalf("unexpected first task: %+v err=%+v", t1, apiErr)
	}
	if _, err := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "IQ3_XXS"}); err == nil || err.Code != "conflict" || err.Details["reason"] != "polystrata_setup_active" {
		t.Fatalf("expected polystrata_setup_active conflict for distinct 2nd model, got %+v", err)
	}
	if dup, err := s.CreatePolystrataModelAcquire(PolystrataModelRequest{Family: "qwen", Model: "Q2_0"}); err != nil || dup.TaskId != t1.TaskId {
		t.Fatalf("expected same model to deduplicate to %s, got %+v err=%+v", t1.TaskId, dup, err)
	}
	close(releaseEngine)

	failed := waitDownloadState(t, s, func(d DownloadTask) bool {
		return d.Kind == "polystrata_model" && d.State == "failed" && d.Error != nil
	})
	configureTestService(s, "", os.Args[0])
	activeModel, apiErr := s.RetryDownload(failed.TaskId)
	if apiErr != nil || activeModel.Kind != "polystrata_model" {
		t.Fatalf("RetryDownload(failed chained model) failed: %+v err=%+v", activeModel, apiErr)
	}
	if _, err := s.CreatePolystrataSetup(PolystrataSetupRequest{EngineOnly: true}); err == nil || err.Code != "conflict" || err.Details["reason"] != "polystrata_setup_active" {
		t.Fatalf("expected engine setup blocked while polystrata_model is active, got %+v", err)
	}
	s.mu.Lock()
	inUse := activeModel.InstallationPath != nil && s.isEngineDirInUseLocked(filepath.Dir(*activeModel.InstallationPath))
	s.mu.Unlock()
	if !inUse {
		t.Fatal("expected isEngineDirInUseLocked to protect engine dir referenced by active polystrata_model")
	}
	close(releaseModel)
}
