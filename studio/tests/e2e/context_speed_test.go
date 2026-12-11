package e2e

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"inferyard/internal/bundles"
	iyruntime "inferyard/internal/runtime"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestContextSpeedPublicCLI(t *testing.T) {
	if strings.TrimSpace(os.Getenv("STUDIO_SPEED_E2E_ROOT")) == "" {
		allowParallel(t)
	}
	cli := ResolveCLI(t)
	env := NewEnv(t, cli)
	root := t.TempDir()
	if keep := os.Getenv("STUDIO_SPEED_E2E_ROOT"); keep != "" {
		root = keep
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	root = evalPath(root)
	output := filepath.Join(root, "output")
	if err := os.MkdirAll(output, 0o700); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, "fixture")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Public CLI `init --bundle zh-context-speed` accepts the approved bundle.
	accepted := filepath.Join(work, "draft-accepted")
	code, _, initResp, initErr := runGoCLICommand(t, env, "init", "--bundle", "zh-context-speed", "--out", accepted)
	if code != 0 || initResp["status"] != "prepared" {
		t.Fatalf("init accepted failed: code=%d resp=%+v stderr=%s", code, initResp, initErr)
	}
	bundlePath := filepath.Join(accepted, "bundles", "zh-context-speed.json")
	if _, err := os.Stat(bundlePath); err != nil {
		t.Fatalf("expected exported bundle at %s: %v", bundlePath, err)
	}

	// 2. Public CLI `init --bundle <invalid>` rejects empty cases without creating target dir.
	rawBundle, err := bundles.BundleBytes("zh-context-speed")
	if err != nil {
		t.Fatalf("BundleBytes: %v", err)
	}
	var broken map[string]any
	if err := json.Unmarshal(rawBundle, &broken); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}
	broken["cases"] = []any{}
	brokenPath := filepath.Join(work, "broken-bundle.json")
	writeJSONFile(t, brokenPath, broken)
	refused := filepath.Join(work, "invalid-refused")
	badCode, _, badResp, _ := runGoCLICommand(t, env, "init", "--bundle", brokenPath, "--out", refused)
	writeJSONFile(t, filepath.Join(output, "validation-rejection.json"), map[string]any{
		"exit_code": badCode, "response": badResp,
	})
	if badCode != 2 || badResp["status"] != "blocked" || badResp["details"] != nil {
		t.Fatalf("invalid bundle rejection mismatch: code=%d resp=%+v", badCode, badResp)
	}
	if _, statErr := os.Stat(refused); !os.IsNotExist(statErr) {
		t.Fatalf("refused output dir must not be created: %v", statErr)
	}

	// 3. Public CLI `plan --preset context-speed` + in-process Prism run + CLI `speed-results`.
	const nCtx = 65536
	server := newFakeSpeedPrism(t, filepath.Join(work, "fixture-model.gguf"), nCtx)
	cfgPath, _, _ := writeSpeedFixtureConfig(t, work, bundlePath, server.srv.URL, nCtx)
	planDir := filepath.Join(work, "plan")
	planCode, _, planResp, planErr := runGoCLICommand(t, env,
		"plan", "--preset", "context-speed", "--config", cfgPath, "--out", planDir,
	)
	if planCode != 0 || planResp["status"] != "frozen" {
		t.Fatalf("plan --preset context-speed failed: code=%d resp=%+v stderr=%s", planCode, planResp, planErr)
	}

	batchDir := filepath.Join(work, "batch")
	runRes := iyruntime.ExecuteBatchRun(t.Context(), iyruntime.BatchRunOptions{
		PlanDir:        filepath.Join(planDir, "plan.json"),
		OutputRoot:     batchDir,
		LockPath:       filepath.Join(env.HostLockDir, "host.lock"),
		StatePath:      filepath.Join(env.HostLockDir, "host-state.json"),
		PreflightFn:    syntheticSpeedPreflight(server.srv.URL),
		EnvironmentFn:  syntheticSpeedEnvSnapshot,
		SamplerFactory: syntheticSpeedSampler,
	})
	if runRes.ExitCode != 0 || runRes.Status != "finished" || runRes.Completeness != "complete" {
		t.Fatalf("context-speed batch run failed: %+v", runRes)
	}
	if got := server.RequestCount(); got != 5 {
		t.Fatalf("expected 5 formal requests to fake Prism server, got %d", got)
	}

	beforeHashes := treeHashes(t, batchDir)
	beforeCalls := server.CallsSnapshot()
	resCode, raw, _, resErr := runGoCLICommand(t, env, "speed-results", "--batch", batchDir)
	if resCode != 0 {
		t.Fatalf("speed-results failed: code=%d stderr=%s stdout=%s", resCode, resErr, string(raw))
	}
	afterHashes := treeHashes(t, batchDir)
	if !maps.Equal(beforeHashes, afterHashes) {
		t.Fatalf("speed-results mutated batch directory")
	}
	if afterCalls := server.CallsSnapshot(); !slices.Equal(beforeCalls, afterCalls) {
		t.Fatalf("speed-results triggered extra HTTP requests: before=%v after=%v", beforeCalls, afterCalls)
	}
	if htmlCount := countHTMLFiles(t, batchDir); htmlCount != 0 {
		t.Fatalf("expected zero HTML files under batch dir, got %d", htmlCount)
	}
	if err := os.WriteFile(filepath.Join(output, "result.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(output, "evidence.json"), map[string]any{
		"batch": batchDir, "exit_code": resCode, "request_count": 5, "read_added_requests": 0,
		"before": beforeHashes, "after": afterHashes, "html_count": 0,
		"fixture_boundary": "synthetic host and localhost httptest Prism engine",
	})

	result, err := inferyard.ParseContextSpeed(raw, 0)
	if err != nil {
		t.Fatalf("Studio rejected real CLI: %v", err)
	}
	if len(result.Samples) != 5 || result.Summary == nil || result.Measurement.ValidCount != 5 ||
		result.Summary.Columns.Time.Median != 0.4 || result.Summary.Columns.Prefill.Median != 250 || result.Summary.Columns.Decode.Median != 510 {
		t.Fatalf("wrong production projection: %+v", result)
	}
	t.Logf("Synthetic CLI result and original hash evidence: %s", output)
}

func TestStartContextSpeed64KFreshWorkspace(t *testing.T) {
	allowParallel(t)
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("context-speed community candidate requires darwin/arm64 or windows/x64")
	}
	cli := ResolveCLI(t)
	env := NewEnv(t, cli)

	if err := os.MkdirAll(env.Models, 0o700); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(env.Models, "fake-speed-262k.gguf")
	if err := os.WriteFile(modelFile, append(fakeGGUFWithContext(262144), make([]byte, 4096)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		setupWindowsCommunityFake(t, env.Workspace)
	} else {
		engDir := filepath.Join(env.Workspace, "engines", "fake-llama")
		stageFakeEngineBinary(t, filepath.Join(engDir, "llama-server"), "standalone")
		if err := os.WriteFile(filepath.Join(engDir, "libggml-metal.dylib"), []byte("metal-stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	service := newTestService(t, env, 30*time.Second, false)
	updateSettings(t, service, map[string]any{"inferyard_path": cli, "workspace_root": env.Workspace})
	_ = service.RefreshAssets()
	modelName, engineName := discoverFakeAssets(t, service, func(m core.ModelAsset) bool {
		return m.Name == "fake-speed-262k.gguf"
	})
	waitUntil(t, 30*time.Second, 25*time.Millisecond, "device and registry idle", func() bool {
		return !service.Device().Refreshing && !service.Registry().Refreshing
	})
	_ = service.Settings()
	beforeSeq := len(env.Recorder.Records())

	started, apiErr := service.StartContextSpeed(core.StartContextSpeedRequest{
		Model: modelName, Engine: engineName, Context: 65536,
	})
	if apiErr != nil {
		t.Fatalf("StartContextSpeed failed: %+v", apiErr)
	}

	var opsDir string
	waitUntil(t, 45*time.Second, 50*time.Millisecond, "context-speed queued/running; stderr="+lastStderr(env.Recorder), func() bool {
		for _, task := range service.RunTasks() {
			if task.TaskId != started.TaskId {
				continue
			}
			if task.State == "failed" {
				t.Fatalf("context-speed task failed during setup: %+v (stderr: %s)", task.Error, lastStderr(env.Recorder))
			}
			if task.ContextSpeed != nil {
				opsDir = task.ContextSpeed.Operations
				stage := task.ContextSpeed.Stage
				if stage == "queued" || stage == "running" || task.State == "running" || task.ContextSpeed.Plan != nil {
					return true
				}
			}
		}
		return false
	})
	_, _ = service.CancelRun(started.TaskId)

	var unexpectedCLICmds []string
	for _, rec := range env.Recorder.Records()[beforeSeq:] {
		if len(rec.Argv) < 2 {
			continue
		}
		cmd := strings.Join(rec.Argv[1:min(len(rec.Argv), 3)], " ")
		if strings.HasPrefix(cmd, "--version") {
			continue
		}
		unexpectedCLICmds = append(unexpectedCLICmds, cmd)
	}
	if len(unexpectedCLICmds) != 0 {
		t.Fatalf("expected 0 CLI subprocess calls during pure-Go context-speed prep, got %v", unexpectedCLICmds)
	}
	for _, rel := range []string{
		filepath.Join("candidates", "selected", "candidate.toml"),
		filepath.Join("bound", "selected", "config.toml"),
		filepath.Join("plans", "selected", "plan.json"),
	} {
		if _, err := os.Stat(filepath.Join(opsDir, rel)); err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
	}
}
