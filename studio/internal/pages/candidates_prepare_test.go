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

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestPrepareLocalCombinationBatchesMultipleBundlesInSingleCLIInvocation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	modelA := filepath.Join(root, "models", "A.gguf")
	modelB := filepath.Join(root, "models", "B.gguf")
	write(modelA, []byte("model-a"))
	write(modelB, []byte("model-b"))
	engine := filepath.Join(root, "engines", "release", "engine", "llama-server.exe")
	write(engine, []byte("engine"))
	receipt := filepath.Join(root, "engines", "release", "runtime-receipt.json")
	write(receipt, []byte(`{"fixture":true}`))

	bundles := []string{"zh-core", "zh-svg-pelican", "zh-extra"}
	for _, b := range bundles {
		write(filepath.Join(root, "bundles", b+".json"), []byte(fmt.Sprintf(`{"bundle_id":%q,"version":"1.0"}`, b)))
	}

	var createCalls, describeCalls, progressCalls, checkCalls int
	var capturedCreateArgs []string

	collectRepeated := func(args []string, name string) []string {
		var out []string
		for i := 0; i+1 < len(args); i++ {
			if args[i] == name {
				out = append(out, args[i+1])
			}
		}
		return out
	}
	flag := func(args []string, name string) string {
		vals := collectRepeated(args, name)
		if len(vals) > 0 {
			return vals[0]
		}
		return ""
	}

	execute := func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		switch args[0] {
		case "--version":
			return inferyard.Execution{Stdout: []byte("inferyard fixture source=release")}, nil
		case "assets":
			raw := []byte(fmt.Sprintf(`{"command":"assets scan","status":"inspected","completeness":"complete","run_id":null,"evidence_dir":null,"limitations":[],"details":{"schema_version":3,"definition":"asset-scan.v1","models":[{"path":%q,"format":"gguf","size_bytes":7,"architecture":"qwen3","context_length":32768,"available":true,"reason":null},{"path":%q,"format":"gguf","size_bytes":7,"architecture":"qwen3","context_length":32768,"available":true,"reason":null}],"model_requests_sent":0}}`, modelA, modelB))
			return inferyard.Execution{Stdout: raw}, nil
		case "device-check":
			raw := []byte(fmt.Sprintf(`{"command":"device-check","status":"inspected","completeness":"complete","limitations":[],"details":{"kind":"device_preflight.v1","hardware":{},"platform_capabilities":{},"recommendation":{"status":"recommended"},"models":[{"path":%q,"status":"available"},{"path":%q,"status":"available"}]}}`, modelA, modelB))
			return inferyard.Execution{Stdout: raw}, nil
		case "progress":
			progressCalls++
			return inferyard.Execution{ExitCode: 2}, nil
		case "engine":
			checkCalls++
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
			if runtime.GOOS == "windows" {
				if flag(args, "--engine") != "" || flag(args, "--runtime-receipt") != receipt {
					return inferyard.Execution{ExitCode: 2}, nil
				}
			} else if flag(args, "--engine") != engine {
				return inferyard.Execution{ExitCode: 2}, nil
			}
			gotModel := flag(args, "--model")
			bundleArgs := collectRepeated(args, "--bundle")
			outArgs := collectRepeated(args, "--out")
			if gotModel != modelB || len(bundleArgs) != len(bundles) || len(outArgs) != len(bundles) {
				return inferyard.Execution{ExitCode: 2}, nil
			}
			hash := strings.Repeat("b", 64)
			var items []map[string]any
			resultsDir := filepath.Join(root, "results")
			for i, outDir := range outArgs {
				bPath := bundleArgs[i]
				candFile := filepath.Join(outDir, "candidate.toml")
				instFile := filepath.Join(outDir, "installation.json")
				tmplFile := filepath.Join(outDir, "chat-template.jinja")
				write(instFile, []byte("{}\n"))
				write(tmplFile, []byte("{{ messages }}"))
				toml := fmt.Sprintf("schema_version = 3\ndefinition = \"local-engine-config.v1\"\n[bundle]\npath = %q\nversion = \"1.0\"\n[output]\nroot = %q\n", bPath, resultsDir)
				write(candFile, []byte(toml))
				desc := map[string]any{
					"schema_version": 3,
					"definition":     "local-engine-description.v2",
					"family":         "llama-cpp",
					"launch": map[string]any{
						"kind":              "direct_process",
						"argv":              []string{engine, "-m", gotModel},
						"working_directory": filepath.Dir(engine),
						"environment":       map[string]string{},
						"ownership":         "operator",
					},
					"assets": map[string]any{
						"installation": map[string]any{"path": instFile, "sha256": hash, "declaration_sha256": hash},
						"model":        map[string]any{"path": gotModel, "kind": "gguf"},
						"template":     map[string]any{"path": tmplFile, "sha256": hash},
					},
					"generation":               map[string]any{"max_tokens": 512, "temperature": 0},
					"conditions":               map[string]any{"context_size": 8192},
					"safety":                   map[string]any{"interval_seconds": 1, "check_environment": false},
					"endpoint":                 map[string]any{"url": "http://127.0.0.1:48857", "server_pid": 1, "process_start_ticks": 1},
					"bound":                    false,
					"effective_parameters":     nil,
					"effective_template":       nil,
					"effective_unknown_reason": "requires_live_engine_observation",
					"model_requests_sent":      0,
				}
				items = append(items, map[string]any{
					"bundle":      bPath,
					"bundle_id":   bundles[i],
					"out":         outDir,
					"candidate":   candFile,
					"description": desc,
				})
			}
			details := map[string]any{
				"out":                outArgs[0],
				"candidate":          filepath.Join(outArgs[0], "candidate.toml"),
				"installation":       filepath.Join(outArgs[0], "installation.json"),
				"declaration_sha256": hash,
				"family":             "llama-cpp",
				"model":              gotModel,
				"bundle":             bundleArgs[0],
				"candidates":         items,
			}
			raw, _ := json.Marshal(map[string]any{
				"command": "config create", "status": "prepared", "completeness": "complete",
				"run_id": nil, "evidence_dir": nil, "limitations": []string{}, "details": details,
			})
			return inferyard.Execution{Stdout: raw}, nil
		}
		return inferyard.Execution{}, fmt.Errorf("unexpected command: %v", args)
	}

	binary, _ := os.Executable()
	modelsDir := filepath.Dir(modelA)
	raw, _ := json.Marshal(core.UserSettings{InferyardPath: &binary, WorkspaceRoot: &root, ExtraModelsRoots: []string{modelsDir}})
	settings := filepath.Join(root, "settings.json")
	write(settings, raw)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service, err := core.New(ctx, core.Options{SettingsPath: settings, Execute: execute})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Shutdown(context.Background())

	deadline := time.Now().Add(5 * time.Second)
	for service.Registry().Refreshing && time.Now().Before(deadline) {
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

	res, apiErr := prepareLocalCombination(ctx, service, core.LocalCandidateRequest{
		ModelName:  "B.gguf",
		EngineName: engineName,
		Bundles:    bundles,
	})
	if apiErr != nil {
		t.Fatalf("prepareLocalCombination failed: %+v (args=%v)", apiErr, capturedCreateArgs)
	}
	if createCalls != 1 {
		t.Fatalf("config create subprocess count = %d, want 1", createCalls)
	}
	if describeCalls != 0 || progressCalls != 0 || checkCalls != 0 {
		t.Fatalf("unexpected auxiliary subprocesses: describe=%d progress=%d check=%d", describeCalls, progressCalls, checkCalls)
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
