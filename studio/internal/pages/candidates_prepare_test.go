package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/internal/engines"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestPrepareLocalCombinationBatchesMultipleBundlesInSingleCLIInvocation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeExec := func(path string, data []byte) {
		t.Helper()
		writeTestFile(t, path, data)
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	modelA, modelB := filepath.Join(root, "models", "A.gguf"), filepath.Join(root, "models", "B.gguf")
	writeExec(modelA, []byte("model-a"))
	writeExec(modelB, []byte("model-b"))
	engine := filepath.Join(root, "engines", "release", "engine", "llama-server.exe")
	receipt := filepath.Join(root, "engines", "release", "runtime-receipt.json")
	writeExec(engine, []byte("engine"))
	writeExec(receipt, []byte(`{"fixture":true}`))

	bundles := []string{"zh-core", "zh-svg-pelican", "zh-extra"}
	for _, b := range bundles {
		writeExec(filepath.Join(root, "bundles", b+".json"), []byte(fmt.Sprintf(`{"bundle_id":%q,"version":"1.0"}`, b)))
	}

	var createCalls, describeCalls, progressCalls, checkCalls int
	var capturedCreateArgs []string
	collectRepeated := func(args []string, name string) (out []string) {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == name {
				out = append(out, args[i+1])
			}
		}
		return out
	}
	flag := func(args []string, name string) string {
		if vals := collectRepeated(args, name); len(vals) > 0 {
			return vals[0]
		}
		return ""
	}

	t.Cleanup(core.SetTestScanAssets(func(_ context.Context, _ platforms.ScanAssetsOptions) (*platforms.AssetScanExecution, error) {
		return &platforms.AssetScanExecution{
			ExitCode: 0, Status: "scanned", Completeness: "complete", Limitations: []string{},
			Details: map[string]any{
				"definition": "asset-scan.v1",
				"models": []map[string]any{
					{"name": "A.gguf", "path": modelA, "format": "gguf", "size_bytes": int64(7), "architecture": "qwen3", "context_length": int64(32768), "available": true, "reason": nil},
					{"name": "B.gguf", "path": modelB, "format": "gguf", "size_bytes": int64(7), "architecture": "qwen3", "context_length": int64(32768), "available": true, "reason": nil},
				},
				"engines":             []any{},
				"model_requests_sent": 0,
			},
		}, nil
	}))
	t.Cleanup(core.SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		checkCalls++
		return &engines.CheckExecution{ExitCode: 2, Status: "blocked", Completeness: "incomplete", Limitations: []string{"invalid_input"}}, nil
	}))

	execute := func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		switch args[0] {
		case "--version":
			return inferyard.Execution{Stdout: []byte("inferyard fixture source=release")}, nil
		case "progress":
			progressCalls++
			return inferyard.Execution{ExitCode: 2}, nil
		case "config":
			if args[1] == "describe" {
				describeCalls++
				return inferyard.Execution{ExitCode: 2}, nil
			}
			if args[1] != "create" {
				return inferyard.Execution{}, fmt.Errorf("unexpected config command: %v", args)
			}
			createCalls++
			capturedCreateArgs = append([]string(nil), args...)
			if (runtime.GOOS == "windows" && (flag(args, "--engine") != "" || flag(args, "--runtime-receipt") != receipt)) ||
				(runtime.GOOS != "windows" && flag(args, "--engine") != engine) {
				return inferyard.Execution{ExitCode: 2}, nil
			}
			gotModel, bundleArgs, outArgs := flag(args, "--model"), collectRepeated(args, "--bundle"), collectRepeated(args, "--out")
			if gotModel != modelB || len(bundleArgs) != len(bundles) || len(outArgs) != len(bundles) {
				return inferyard.Execution{ExitCode: 2}, nil
			}
			hash, resultsDir := strings.Repeat("b", 64), filepath.Join(root, "results")
			var items []map[string]any
			for i, outDir := range outArgs {
				bPath := bundleArgs[i]
				candFile, instFile, tmplFile := filepath.Join(outDir, "candidate.toml"), filepath.Join(outDir, "installation.json"), filepath.Join(outDir, "chat-template.jinja")
				writeExec(instFile, []byte("{}\n"))
				writeExec(tmplFile, []byte("{{ messages }}"))
				writeExec(candFile, []byte(fmt.Sprintf("schema_version = 3\ndefinition = \"local-engine-config.v1\"\n[bundle]\npath = %q\nversion = \"1.0\"\n[output]\nroot = %q\n", bPath, resultsDir)))
				items = append(items, map[string]any{
					"bundle": bPath, "bundle_id": bundles[i], "out": outDir, "candidate": candFile,
					"description": map[string]any{
						"schema_version": 3, "definition": "local-engine-description.v2", "family": "llama-cpp",
						"launch": map[string]any{"kind": "direct_process", "argv": []string{engine, "-m", gotModel}, "working_directory": filepath.Dir(engine), "environment": map[string]string{}, "ownership": "operator"},
						"assets": map[string]any{
							"installation": map[string]any{"path": instFile, "sha256": hash, "declaration_sha256": hash},
							"model":        map[string]any{"path": gotModel, "kind": "gguf"},
							"template":     map[string]any{"path": tmplFile, "sha256": hash},
						},
						"generation": map[string]any{"max_tokens": 512, "temperature": 0},
						"conditions": map[string]any{"context_size": 8192},
						"safety":     map[string]any{"interval_seconds": 1, "check_environment": false},
						"endpoint":   map[string]any{"url": "http://127.0.0.1:48857", "server_pid": 1, "process_start_ticks": 1},
						"bound":      false, "effective_parameters": nil, "effective_template": nil,
						"effective_unknown_reason": "requires_live_engine_observation", "model_requests_sent": 0,
					},
				})
			}
			raw, _ := json.Marshal(map[string]any{
				"command": "config create", "status": "prepared", "completeness": "complete",
				"run_id": nil, "evidence_dir": nil, "limitations": []string{},
				"details": map[string]any{
					"out": outArgs[0], "candidate": filepath.Join(outArgs[0], "candidate.toml"),
					"installation": filepath.Join(outArgs[0], "installation.json"), "declaration_sha256": hash,
					"family": "llama-cpp", "model": gotModel, "bundle": bundleArgs[0], "candidates": items,
				},
			})
			return inferyard.Execution{Stdout: raw}, nil
		}
		return inferyard.Execution{}, fmt.Errorf("unexpected command: %v", args)
	}

	binary, _ := os.Executable()
	raw, _ := json.Marshal(core.UserSettings{InferyardPath: &binary, WorkspaceRoot: &root, ExtraModelsRoots: []string{filepath.Dir(modelA)}})
	settings := filepath.Join(root, "settings.json")
	writeExec(settings, raw)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service, err := core.New(ctx, core.Options{SettingsPath: settings, Execute: execute})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Shutdown(context.Background())

	for deadline := time.Now().Add(5 * time.Second); service.Registry().Refreshing && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	var engineName string
	for _, e := range service.Registry().Engines {
		if e.Name == "engine · llama-server.exe" {
			engineName = e.Name
		}
	}
	if engineName == "" {
		t.Fatal(service.Registry())
	}

	res, apiErr := prepareLocalCombination(ctx, service, core.LocalCandidateRequest{ModelName: "B.gguf", EngineName: engineName, Bundles: bundles})
	if apiErr != nil {
		t.Fatalf("prepareLocalCombination failed: %+v (args=%v)", apiErr, capturedCreateArgs)
	}
	if createCalls != 1 || describeCalls != 0 || progressCalls != 0 || checkCalls != 0 {
		t.Fatalf("unexpected subprocess counts: create=%d describe=%d progress=%d check=%d", createCalls, describeCalls, progressCalls, checkCalls)
	}
	if len(res.localCandidates) != len(bundles) {
		t.Fatalf("prepared %d candidates, want %d", len(res.localCandidates), len(bundles))
	}
	for i, cand := range res.localCandidates {
		if cand.Bundle != bundles[i] || cand.Family != "llama-cpp" || cand.Description == nil {
			t.Fatalf("candidate[%d] = %+v", i, cand)
		}
	}
}
