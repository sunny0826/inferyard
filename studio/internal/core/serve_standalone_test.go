package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setupStandaloneTestService(
	t *testing.T,
	supportsServe bool,
	prepareCalls *atomic.Int32,
	totalCLICalls *atomic.Int32,
) (*Service, string, string, string) {
	t.Helper()
	t.Setenv("ENGINE_HELPER", "1")
	workspace := t.TempDir()
	modelsDir := filepath.Join(workspace, "models")
	enginesDir := filepath.Join(workspace, "engines")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(enginesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(modelsDir, "tiny.gguf")
	if err := os.WriteFile(modelFile, []byte("GGUF"), 0o600); err != nil {
		t.Fatal(err)
	}
	helperBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	engineDir := filepath.Join(enginesDir, "llama-test")
	if err := os.MkdirAll(engineDir, 0o755); err != nil {
		t.Fatal(err)
	}
	engineBin := filepath.Join(engineDir, "llama-server")
	script := "#!/bin/sh\nexec " + strconv.Quote(helperBin) + " \"$@\"\n"
	if err := os.WriteFile(engineBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(t.TempDir(), "inferyard")
	if err := os.WriteFile(fakeCLI, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rawSettings, _ := json.Marshal(UserSettings{
		WorkspaceRoot: &workspace,
		InferyardPath: &fakeCLI,
	})
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settingsPath, rawSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	schemaPath := filepath.Join("..", "..", "..", "cli", "schemas", "serve_plan.schema.json")
	schemaBytes, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}

	sizeBytes := int64(4)
	ctxLen := int64(32768)
	arch := "llama"
	scanPayload := inferyard.AssetScan{
		Definition: inferyard.AssetScanDefinition,
		Models: []inferyard.ScannedModel{
			{
				Path:          modelFile,
				Name:          "tiny.gguf",
				Format:        "gguf",
				SizeBytes:     &sizeBytes,
				Architecture:  &arch,
				ContextLength: &ctxLen,
				Available:     true,
			},
		},
		Engines: []inferyard.ScannedEngine{
			{
				Path:       engineBin,
				ModifiedNs: time.Now().UnixNano(),
			},
		},
	}
	scanDetails, _ := json.Marshal(scanPayload)
	scanResult, _ := json.Marshal(map[string]any{
		"command":      "assets scan",
		"status":       "scanned",
		"completeness": "complete",
		"limitations":  []string{},
		"details":      json.RawMessage(scanDetails),
	})

	s, err := New(context.Background(), Options{
		SettingsPath:       settingsPath,
		EngineStartTimeout: 3 * time.Second,
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if totalCLICalls != nil {
				totalCLICalls.Add(1)
			}
			if out, ok := version(args); ok {
				return out, nil
			}
			if len(args) >= 2 && args[0] == "assets" && args[1] == "scan" {
				return inferyard.Execution{ExitCode: 0, Stdout: scanResult}, nil
			}
			if len(args) == 2 && args[0] == "--schema" && args[1] == "serve_plan" {
				if !supportsServe {
					return inferyard.Execution{ExitCode: 2, Stderr: []byte("invalid choice")}, nil
				}
				return inferyard.Execution{ExitCode: 0, Stdout: schemaBytes}, nil
			}
			if len(args) >= 2 && args[0] == "serve" && args[1] == "prepare" {
				prepareCalls.Add(1)
				var modelArg, portArg, outArg string
				for i := 2; i+1 < len(args); i++ {
					switch args[i] {
					case "--model":
						modelArg = args[i+1]
					case "--port":
						portArg = args[i+1]
					case "--out":
						outArg = args[i+1]
					}
				}
				if err := os.MkdirAll(outArg, 0o700); err != nil {
					t.Fatal(err)
				}
				plan := inferyard.ServePlan{
					SchemaVersion:    3,
					Argv:             []string{engineBin, "--host", "127.0.0.1", "--port", portArg},
					Environment:      map[string]string{},
					WorkingDirectory: filepath.Dir(engineBin),
					Endpoint:         "http://127.0.0.1:" + portArg,
					ModelPath:        modelArg,
					ModelKind:        "gguf",
					ContextSize:      8192,
					Family:           "llama-cpp",
					Adapter:          "prism_llama_server_v1",
					Local:            false,
				}
				if idx := indexOfArg(args, "--context-size"); idx >= 0 && idx+1 < len(args) {
					if ctxVal, err := strconv.ParseInt(args[idx+1], 10, 64); err == nil {
						plan.ContextSize = ctxVal
					}
				}
				rawPlan, _ := json.Marshal(plan)
				if err := os.WriteFile(filepath.Join(outArg, "serve-plan.json"), rawPlan, 0o600); err != nil {
					t.Fatal(err)
				}
				return inferyard.Execution{ExitCode: 0, Stdout: []byte(`{"command":"serve prepare","status":"prepared","completeness":"complete","limitations":[]}`)}, nil
			}
			return inferyard.Execution{ExitCode: 2, Stderr: []byte("unexpected: " + strings.Join(args, " "))}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.ShutdownWithOptions(ctx, true)
	})

	s.registryRoots = func(w string) []string { return []string{filepath.Join(w, "engines")} }
	s.mu.Lock()
	s.assets.Snapshot = scanDetails
	s.assets.Parsed = &scanPayload
	s.mu.Unlock()

	reg := s.Registry()
	if len(reg.Models) == 0 || len(reg.Engines) == 0 {
		t.Fatalf("expected seeded model and engine in registry, got %+v", reg)
	}
	return s, workspace, reg.Models[0].Name, reg.Engines[0].Name
}

func indexOfArg(args []string, target string) int {
	for i, a := range args {
		if a == target {
			return i
		}
	}
	return -1
}

func TestStartStandaloneRejectsSymlinkServeRootAndInstallationExecutableChange(t *testing.T) {
	var calls atomic.Int32
	s, workspace, model, engine := setupStandaloneTestService(t, true, &calls, nil)

	// In-workspace symlinked <slug> directory is also rejected.
	slug := standaloneSlug(model, engine, 8192)
	otherDir := filepath.Join(workspace, "serve", "other-combo")
	if err := os.MkdirAll(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherDir, filepath.Join(workspace, "serve", slug)); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model: model, Engine: engine, ContextSize: 8192,
	}); apiErr == nil || apiErr.Code != "invalid_input" {
		t.Fatalf("expected invalid_input for symlinked slug dir, got %+v", apiErr)
	}
	_ = os.RemoveAll(filepath.Join(workspace, "serve"))

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(workspace, "serve")); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model: model, Engine: engine, ContextSize: 8192,
	}); apiErr == nil || apiErr.Code != "invalid_input" {
		t.Fatalf("expected invalid_input for symlinked serve dir, got %+v", apiErr)
	}

	// Two venv python symlinks pointing to the same base interpreter must NOT share cache.
	instDir := t.TempDir()
	basePython := filepath.Join(instDir, "base-python")
	if err := os.WriteFile(basePython, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	venvA := filepath.Join(instDir, "venv-a", "bin", "python")
	venvB := filepath.Join(instDir, "venv-b", "bin", "python")
	for _, link := range []string{venvA, venvB} {
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(basePython, link); err != nil {
			t.Fatal(err)
		}
	}
	instPath := filepath.Join(instDir, "installation.json")
	writeInst := func(exe string) {
		raw, _ := json.Marshal(map[string]any{"executable": exe, "family": "vllm"})
		if err := os.WriteFile(instPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeInst(venvA)
	modelDir := filepath.Join(instDir, "hf-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	planPath := filepath.Join(t.TempDir(), "serve-plan.json")
	planRaw, _ := json.Marshal(inferyard.ServePlan{
		SchemaVersion:    3,
		Argv:             []string{venvA, "--host", "127.0.0.1", "--port", strconv.Itoa(port)},
		Environment:      map[string]string{},
		WorkingDirectory: instDir,
		Endpoint:         "http://127.0.0.1:" + strconv.Itoa(port),
		ModelPath:        modelDir,
		ModelKind:        "directory",
		ContextSize:      8192,
		Family:           "vllm",
		Adapter:          "local_openai_v1",
		Local:            true,
	})
	if err := os.WriteFile(planPath, planRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	eng := registryEntry{installation: instPath, family: "vllm"}
	if _, _, _, ok := loadCachedStandalonePlan(planPath, modelDir, eng, 8192); !ok {
		t.Fatalf("expected cached venvA plan to be reusable")
	}
	writeInst(venvB)
	if _, _, _, ok := loadCachedStandalonePlan(planPath, modelDir, eng, 8192); ok {
		t.Fatalf("expected cached plan to invalidate when switching venvA -> venvB symlink")
	}
	// Symlinked serve-plan.json must be rejected.
	writeInst(venvA)
	linkPlan := filepath.Join(t.TempDir(), "serve-plan.json")
	if err := os.Symlink(planPath, linkPlan); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := loadCachedStandalonePlan(linkPlan, modelDir, eng, 8192); ok {
		t.Fatalf("expected symlinked serve-plan.json to be rejected")
	}
}
