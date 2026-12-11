package e2e

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	iyruntime "inferyard/internal/runtime"
)

const speedFixtureTemplate = "fixture-template"

type fakeSpeedPrism struct {
	srv       *httptest.Server
	modelPath string
	nCtx      int
	mu        sync.Mutex
	calls     []string
	requests  []map[string]any
	params    map[string]any
}

func newFakeSpeedPrism(t *testing.T, modelPath string, nCtx int) *fakeSpeedPrism {
	t.Helper()
	fp := &fakeSpeedPrism{
		modelPath: modelPath,
		nCtx:      nCtx,
		params:    map[string]any{},
	}
	fp.srv = httptest.NewServer(http.HandlerFunc(fp.handle))
	t.Cleanup(fp.srv.Close)
	return fp
}

func (f *fakeSpeedPrism) CallsSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeSpeedPrism) RequestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeSpeedPrism) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.URL.Path)
	f.mu.Unlock()
	switch r.URL.Path {
	case "/health":
		writeJSON(w, map[string]any{"status": "ok"})
	case "/slots":
		f.handleSlots(w)
	case "/props":
		writeJSON(w, map[string]any{
			"build_info":                  evidence.PrismBuild,
			"total_slots":                 1,
			"default_generation_settings": map[string]any{"n_ctx": f.nCtx},
			"model_path":                  f.modelPath,
			"chat_template":               speedFixtureTemplate,
		})
	case "/apply-template":
		f.handleApplyTemplate(w, r)
	case "/tokenize":
		f.handleTokenize(w, r)
	case "/v1/chat/completions":
		f.handleChatCompletions(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeSpeedPrism) handleSlots(w http.ResponseWriter) {
	f.mu.Lock()
	cp := make(map[string]any, len(f.params))
	for k, v := range f.params {
		cp[k] = v
	}
	f.mu.Unlock()
	writeJSON(w, []map[string]any{{
		"id": 0, "is_processing": false, "params": cp, "n_ctx": f.nCtx,
	}})
}

func (f *fakeSpeedPrism) handleApplyTemplate(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	readJSON(r, &body)
	prompt := "probe-rendered"
	if len(firstMessageContent(body)) > 1000 {
		prompt = "formal-rendered"
	}
	writeJSON(w, map[string]any{"prompt": prompt})
}

func (f *fakeSpeedPrism) handleTokenize(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	readJSON(r, &body)
	n := 1
	if content, _ := body["content"].(string); content == "formal-rendered" {
		n = 100
	}
	toks := make([]int, n)
	for i := range toks {
		toks[i] = i
	}
	writeJSON(w, map[string]any{"tokens": toks})
}

func (f *fakeSpeedPrism) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	readJSON(r, &body)
	formal := len(firstMessageContent(body)) > 1000
	f.mu.Lock()
	f.requests = append(f.requests, body)
	for k, v := range body {
		f.params[k] = v
	}
	f.mu.Unlock()

	promptN := 1
	if formal {
		promptN = 100
	}
	const outputN = 256
	stream, _ := body["stream"].(bool)
	choice := map[string]any{"index": 0, "finish_reason": "length"}
	if stream {
		choice["delta"] = map[string]any{"content": "fixture"}
	} else {
		choice["message"] = map[string]any{"role": "assistant", "content": "fixture"}
	}
	resp := map[string]any{
		"choices": []map[string]any{choice},
		"usage":   map[string]any{"prompt_tokens": promptN, "completion_tokens": outputN},
		"timings": map[string]any{
			"cache_n": 0, "prompt_n": promptN, "prompt_ms": 400.0,
			"predicted_n": outputN, "predicted_ms": 500.0,
		},
	}
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		writeSSE(w, fl, resp)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if fl != nil {
			fl.Flush()
		}
		return
	}
	writeJSON(w, resp)
}

func firstMessageContent(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return ""
	}
	msg, _ := msgs[0].(map[string]any)
	content, _ := msg["content"].(string)
	return content
}

func runGoCLICommand(t *testing.T, env *Env, args ...string) (int, []byte, map[string]any, string) {
	t.Helper()
	cmd := env.CommandContext(t.Context(), env.CLIPath, args...)
	var stderrBuf syncBuffer
	cmd.Stderr = &stderrBuf
	stdout, err := cmd.Output()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("exec %v failed: %v", args, err)
		}
		exitCode = exitErr.ExitCode()
	}
	var parsed map[string]any
	if uErr := json.Unmarshal(stdout, &parsed); uErr != nil {
		t.Fatalf("CLI %v returned non-JSON stdout (exit=%d stderr=%s): %v\n%s",
			args, exitCode, stderrBuf.String(), uErr, string(stdout))
	}
	return exitCode, stdout, parsed, stderrBuf.String()
}

func writeSpeedFixtureConfig(t *testing.T, dir, bundlePath, endpointURL string, nCtx int) (string, string, string) {
	t.Helper()
	modelPath := filepath.Join(dir, "fixture-model.gguf")
	if err := os.WriteFile(modelPath, fakeGGUFWithContext(uint32(nCtx)), 0o600); err != nil {
		t.Fatal(err)
	}
	tmplPath := filepath.Join(dir, "chat-template.jinja")
	if err := os.WriteFile(tmplPath, []byte(speedFixtureTemplate), 0o600); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, llamaServerBinaryName())
	if err := os.WriteFile(binPath, []byte("synthetic-prism-binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	binSHA := sha256File(t, binPath)
	tmplSHA := sha256File(t, tmplPath)
	manifestPath := filepath.Join(dir, "engine-sha256.json")
	writeJSONFile(t, manifestPath, map[string]string{filepath.Base(binPath): binSHA})

	parsedURL, err := url.Parse(endpointURL)
	if err != nil {
		t.Fatal(err)
	}
	resultsDir := filepath.Join(dir, "results")
	cfgPath := filepath.Join(dir, "speed.toml")
	cfgTOML := fmt.Sprintf(`schema_version = 3
[device]
id = "LAB-LOCAL-001"
client_position = "same_host_native"
[model]
display_name = "synthetic-speed-model"
repo = "fixture/local"
revision = "fixture-v1"
packing = "Q4_K_M"
local_path = %q
template_path = %q
template_sha256 = %q
[engine]
adapter = "prism_llama_server_v1"
release = %q
backend = "cpu"
binary_path = %q
binary_sha256 = %q
runtime_library_manifest = %q
startup_args = ["--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "-m", %q, "--host", %q, "--port", %q, "-ngl", "0", "-t", "6", "-tb", "6", "-c", "%d", "-np", "1", "--reasoning", "off"]
[endpoint]
url = %q
server_pid = %d
process_start_ticks = 67890
[bundle]
path = %q
version = %q
[conditions]
context_size = %d
threads = 6
threads_batch = 6
slots = 1
cache_policy = "disabled"
ac_online = true
profile = "balanced"
governor = "powersave"
epp = "balance_performance"
model_loaded = true
background_load = "synthetic"
[generation]
temperature = 0
top_p = 1
top_k = 1
min_p = 0
presence_penalty = 0
repeat_penalty = 1
seed = 0
seed_support = "supported"
reasoning_mode = "off"
max_tokens = 256
stop = []
[execution]
repeats = 1
concurrency = 1
warmup_count = 0
order = "fixed"
timeout_seconds = 3
[telemetry]
service_rss_required = false
[output]
root = %q
min_available_memory_bytes = 1073741824
min_disk_bytes = 5368709120
`, modelPath, tmplPath, tmplSHA, "prism-"+evidence.PrismBuild, binPath, binSHA, manifestPath,
		modelPath, parsedURL.Hostname(), parsedURL.Port(), nCtx, endpointURL, os.Getpid(), bundlePath, config.ContextSpeedBundleVersion, nCtx, resultsDir)
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, modelPath, binPath
}

func syntheticSpeedEnvSnapshot(_ context.Context) (map[string]any, error) {
	return map[string]any{
		"platform": "Linux", "architecture": "fixture", "kernel": "fixture",
		"cpu_model": "synthetic", "logical_cpus": int64(1),
		"memory_total_bytes": int64(16) << 30, "mem_available_bytes": int64(8) << 30,
		"ac_online": true, "profile": "balanced", "governor": "powersave", "epp": "balance_performance",
		"gpu": map[string]any{"backend": "not_used", "reason": "cpu_only_scope"},
	}, nil
}

func syntheticSpeedPreflight(origin string) iyruntime.PreflightFunc {
	return func(ctx context.Context, cfg map[string]any, _ iyruntime.PreflightOptions) (iyruntime.PreflightResult, error) {
		ep, _ := cfg["endpoint"].(map[string]any)
		pid, _ := ep["server_pid"].(int64)
		ticks, _ := ep["process_start_ticks"].(int64)
		model, _ := cfg["model"].(map[string]any)
		engine, _ := cfg["engine"].(map[string]any)
		tp, _ := model["template_path"].(string)
		td, _ := model["template_sha256"].(string)
		bp, _ := engine["binary_path"].(string)
		bd, _ := engine["binary_sha256"].(string)
		tmplID, err := config.HashFile(ctx, tp, td)
		if err != nil {
			return iyruntime.PreflightResult{}, err
		}
		binID, err := config.HashFile(ctx, bp, bd)
		if err != nil {
			return iyruntime.PreflightResult{}, err
		}
		files := []config.FileIdentity{tmplID, binID}
		fileRecords := []any{
			map[string]any{"path": tmplID.Path, "sha256": tmplID.SHA256},
			map[string]any{"path": binID.Path, "sha256": binID.SHA256},
		}
		envSnap, _ := syntheticSpeedEnvSnapshot(ctx)
		proc := map[string]any{"pid": pid, "start_ticks": ticks, "binary": "verified", "endpoint": "verified"}
		return iyruntime.PreflightResult{
			Identity: map[string]any{
				"origin": origin, "process": proc, "environment": envSnap,
				"verification": "verified", "files": fileRecords,
			},
			Files: files, Origin: origin, Process: proc, Environment: envSnap, RuntimeLibraryHashes: map[string]any{},
		}, nil
	}
}

func syntheticSpeedSampler(sink platforms.TrialSamplerSink, cfg map[string]any, startEnv map[string]any, _ bool) platforms.LiveSampler {
	return platforms.NewMemorySampler(platforms.LiveSamplerOptions{
		Sink: sink, Config: cfg, StartEnvironment: startEnv,
		DisableGPU: true, DisableSensors: true,
		EnvironmentFn: func(_ context.Context, _ map[string]any) (map[string]any, error) {
			return syntheticSpeedEnvSnapshot(context.Background())
		},
	})
}

func treeHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return wErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		hashes[filepath.ToSlash(rel)] = hex.EncodeToString(sha256Of(data))
		return nil
	})
	if err != nil {
		t.Fatalf("hash tree %s: %v", root, err)
	}
	return hashes
}

func countHTMLFiles(t *testing.T, root string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return wErr
		}
		if filepath.Ext(p) == ".html" {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan html under %s: %v", root, err)
	}
	return count
}
