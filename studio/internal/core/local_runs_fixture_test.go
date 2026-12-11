package core

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	iyconfig "inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/preparation"
	"inferyard/internal/provisioning"
	iyruntime "inferyard/internal/runtime"
	"inferyard/studio/internal/inferyard"
)

func runLocalQueueHelper(args []string) {
	_, port := startupAddress(args)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) })
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"service":"strata","loaded":true}`))
	})
	mux.HandleFunc("/unload", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"status":"unloaded"}`)) })
	if http.ListenAndServe("127.0.0.1:"+strconv.Itoa(port), mux) != nil {
		os.Exit(2)
	}
}

const localCandidateTOMLTemplate = `schema_version = 3
definition = "local-engine-config.v1"

[device]
id = "FIXTURE-LOCAL-1"
client_position = "same_host_native"

[model]
display_name = "Fixture Local Model"
repo = "fixture/local"
revision = "v1"
kind = %q
local_path = %q
packing = "Q4_K_M"
template_path = %q
template_sha256 = %q

[engine]
adapter = "local_openai_v1"
family = %q
backend = %q
installation_path = %q
installation_sha256 = %q
%sstartup_args = %s
working_directory = %q
served_model = "fixture-local"
[engine.environment]

[endpoint]
url = %q
server_pid = 1
process_start_ticks = 1

[bundle]
path = %q
version = "fixture-v1"

[generation]
temperature = 0
max_tokens = 32
reasoning_mode = "off"

[conditions]
context_size = 4096
cache_policy = "unknown"
ac_online = true
profile = "balanced"
governor = "unknown"
epp = "unknown"
model_loaded = true
background_load = "idle"

[safety]
interval_seconds = 1.0
check_environment = true

[output]
root = %q
`

type localQueueAssets struct {
	workDir, exePath         string
	modelPath, modelKind     string
	backend                  string
	templatePath, tplSHA     string
	runtimePath, runtimeSHA  string
	psConfigPath, psConfigSH string
}

type localQueueFixture struct {
	s                                    *Service
	mu                                   sync.Mutex
	workspace, results, family, endpoint string
	assets                               localQueueAssets
	candidates                           []CandidateRun
	bindPIDs                             []int64
	runBundles                           []string
	failBundle                           string
	blockRun                             bool
	runStarted                           chan string
}

func writeCanonicalFixtureJSON(t *testing.T, path string, doc any) string {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(doc)
	must(t, err)
	mustWriteFile(t, path, raw, 0o600)
	return evidence.SHA256Bytes(raw)
}

func prepareLocalQueueAssets(t *testing.T, workspace, family string) localQueueAssets {
	t.Helper()
	workDir := filepath.Join(workspace, "engine")
	mustMkdir(t, workDir)
	exePath := writeFakeEngineHelper(t, workDir)
	exeID, err := iyconfig.HashFile(context.Background(), exePath, "")
	must(t, err)

	a := localQueueAssets{workDir: workDir, exePath: exePath, modelKind: "directory", backend: "metal"}
	if family == "llama-cpp" || family == inferyard.PolystrataFamily {
		a.modelKind, a.backend = "gguf", "cpu"
		a.modelPath = filepath.Join(workspace, "model.gguf")
		mustWriteFile(t, a.modelPath, []byte("fixture-gguf"), 0o600)
	} else {
		a.modelPath = filepath.Join(workspace, "model")
		mustMkdir(t, a.modelPath)
	}
	a.templatePath = filepath.Join(workspace, "template.jinja")
	tplBytes := []byte("{{ messages[0].content }}")
	mustWriteFile(t, a.templatePath, tplBytes, 0o600)
	a.tplSHA = evidence.SHA256Bytes(tplBytes)

	if family == inferyard.PolystrataFamily {
		mustWriteFile(t, filepath.Join(workDir, "serve", "server.py"), []byte("# server\n"), 0o600)
		mustWriteFile(t, filepath.Join(workDir, "setup.py"), []byte("# setup\n"), 0o600)
		mustWriteFile(t, filepath.Join(workDir, "engine", "strata"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
		a.psConfigPath = filepath.Join(workspace, "polystrata.json")
		a.psConfigSH = writeCanonicalFixtureJSON(t, a.psConfigPath, map[string]any{
			"args": []any{"--model", a.modelPath, "--max-context", "4096"},
		})
	}
	a.runtimePath = filepath.Join(workspace, "installation.json")
	a.runtimeSHA = writeCanonicalFixtureJSON(t, a.runtimePath, map[string]any{
		"schema_version": int64(3),
		"definition":     iyconfig.LocalRuntimeDefinition,
		"installation": map[string]any{
			"schema_version":    int64(3),
			"definition":        iyconfig.LocalInstallationDefinition,
			"family":            family,
			"executable":        exePath,
			"working_directory": workDir,
			"runtime_roots":     []any{workDir},
			"environment":       map[string]any{},
		},
		"python": nil,
		"roots": []any{
			map[string]any{
				"path": exePath,
				"entries": []any{
					map[string]any{"path": filepath.Base(exePath), "sha256": exeID.SHA256, "size": exeID.Size, "symlink": nil},
				},
			},
		},
		"unresolved_libraries": []any{},
	})
	return a
}

func newLocalQueueFixture(t *testing.T, family string) *localQueueFixture {
	t.Helper()
	if _, _, err := iyconfig.CheckFamilyPlatform(family); err != nil {
		t.Skipf("platform unsupported for local family %s: %v", family, err)
	}
	workspace, err := canonical(t.TempDir())
	must(t, err)
	f := &localQueueFixture{
		workspace: workspace, results: filepath.Join(workspace, "results"),
		family: family, endpoint: fmt.Sprintf("http://127.0.0.1:%d", freePort(t)),
		assets:     prepareLocalQueueAssets(t, workspace, family),
		runStarted: make(chan string, 8),
	}
	t.Cleanup(SetTestBindService(func(_ context.Context, opts preparation.BindServiceOptions) (map[string]any, error) {
		_, _, bundle, err := readConfig(opts.CandidatePath)
		if err != nil {
			return nil, err
		}
		f.mu.Lock()
		f.bindPIDs = append(f.bindPIDs, int64(opts.PID))
		fail := f.failBundle == bundle
		f.mu.Unlock()
		if fail {
			return nil, provisioning.NewPrepError("invalid_input", 2, nil)
		}
		cfgPath := filepath.Join(opts.OutDir, "config.toml")
		return map[string]any{"config": cfgPath}, f.writeConfig(cfgPath, bundle)
	}))
	t.Cleanup(SetTestExecuteSingleRun(f.executeRun))
	f.s = testService(t, f.execute)
	f.s.settings.WorkspaceRoot = &f.workspace
	f.s.engineTimeout = 3 * time.Second
	for _, bundle := range []string{"zh-core", "zh-svg-pelican"} {
		bundleID := bundle
		if bundle == inferyard.DefaultBundleCore {
			bundleID = "zh-core-v3"
		}
		writeTestV3Bundle(t, filepath.Join(workspace, "bundles", bundle+".json"), bundleID)
		path := filepath.Join(workspace, "candidates", bundle, "candidate.toml")
		must(t, f.writeConfig(path, bundle))
		f.candidates = append(f.candidates, CandidateRun{CandidatePath: path, Bundle: bundle, Family: family})
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := f.s.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return f
}

func (f *localQueueFixture) writeConfig(path, bundle string) error {
	bundlePath := filepath.Join(f.workspace, "bundles", bundle+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	port := strings.TrimPrefix(f.endpoint, "http://127.0.0.1:")
	startupArgs := []string{"local-queue-helper", "--host", "127.0.0.1", "--port", port}
	psLines := ""
	if f.assets.psConfigPath != "" {
		psLines = fmt.Sprintf("polystrata_config_path = %q\npolystrata_config_sha256 = %q\n", f.assets.psConfigPath, f.assets.psConfigSH)
	}
	body := fmt.Sprintf(
		localCandidateTOMLTemplate,
		f.assets.modelKind, f.assets.modelPath, f.assets.templatePath, f.assets.tplSHA,
		f.family, f.assets.backend, f.assets.runtimePath, f.assets.runtimeSHA,
		psLines, formatTOMLStringSlice(startupArgs), f.assets.workDir,
		f.endpoint, bundlePath, f.results,
	)
	return os.WriteFile(path, []byte(body), 0o600)
}

func (f *localQueueFixture) execute(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
	if out, ok := cliVersionReply(args); ok {
		return out, nil
	}
	return inferyard.Execution{}, fmt.Errorf("unexpected CLI fixture command %v", args)
}

func (f *localQueueFixture) executeRun(ctx context.Context, opts iyruntime.SingleRunOptions) iyruntime.RunResult {
	_, _, bundle, err := readConfig(opts.ConfigPath)
	if err != nil {
		return iyruntime.RunResult{ExitCode: inferyard.ExitToolError, Status: "error", Completeness: "incomplete", Stderr: err.Error()}
	}
	f.mu.Lock()
	f.runBundles = append(f.runBundles, bundle)
	block := f.blockRun
	f.mu.Unlock()
	f.runStarted <- bundle
	if block {
		<-ctx.Done()
		return iyruntime.RunResult{ExitCode: inferyard.ExitCancelled, Status: "interrupted", Completeness: "incomplete"}
	}
	return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
}

func (f *localQueueFixture) done(t *testing.T, tasks []RunTask) []RunTask {
	t.Helper()
	wait(t, func() bool {
		for _, task := range tasks {
			if v, _ := f.s.RunDetail(task.TaskId); !terminal(v.Task.State) {
				return false
			}
		}
		return true
	})
	out := make([]RunTask, 0, len(tasks))
	for _, task := range tasks {
		v, _ := f.s.RunDetail(task.TaskId)
		out = append(out, v.Task)
	}
	return out
}
