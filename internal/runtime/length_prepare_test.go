package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
)

type lengthPrismServer struct {
	srv        *httptest.Server
	modelPath  string
	mu         sync.Mutex
	busy       bool
	tokenDelay time.Duration
	onTokenize func(r *http.Request, content string)
	countFn    func(content string) int
}

func newLengthPrismServer(t *testing.T, modelPath string, countFn func(string) int) *lengthPrismServer {
	t.Helper()
	ls := &lengthPrismServer{modelPath: modelPath, countFn: countFn}
	ls.srv = httptest.NewServer(http.HandlerFunc(ls.handle))
	t.Cleanup(ls.srv.Close)
	return ls
}

func (s *lengthPrismServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/props":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"build_info":                  evidence.PrismBuild,
			"total_slots":                 1,
			"model_path":                  s.modelPath,
			"chat_template":               "{{ messages }}",
			"default_generation_settings": map[string]any{"n_ctx": 4096},
		})
	case "/slots":
		s.mu.Lock()
		busy := s.busy
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": 0, "is_processing": busy}})
	case "/apply-template":
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		content := ""
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				content = asString(m["content"])
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": "<bos>" + content + "<eos>"})
	case "/tokenize":
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		content := asString(req["content"])
		s.mu.Lock()
		delay, hook, fn := s.tokenDelay, s.onTokenize, s.countFn
		s.mu.Unlock()
		if hook != nil {
			hook(r, content)
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		n := fn(content)
		toks := make([]int, n)
		for i := range toks {
			toks[i] = i + 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tokens": toks})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeLengthSpecFile(t *testing.T, dir, name string, spec map[string]any) string {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(spec)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeConfigWithServer(t *testing.T, baseEnv *prismTestEnv, serverURL, apiKeyEnv string) string {
	t.Helper()
	cfg, err := evidence.ReadJSONObject(baseEnv.configPath)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	asMap(cfg["endpoint"])["url"] = serverURL
	if apiKeyEnv != "" {
		asMap(cfg["endpoint"])["api_key_env"] = apiKeyEnv
	}
	asMap(cfg["engine"])["startup_args"] = []any{
		"-m", baseEnv.modelPath, "--host", parsed.Hostname(), "--port", parsed.Port(),
		"-ngl", "0", "-t", "4", "-tb", "8", "--reasoning", "off",
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
	}
	raw, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(baseEnv.dir, "length-config.json")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrepareLengthPrismMatchedAllArtifacts(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	ls := newLengthPrismServer(t, env.modelPath, func(content string) int {
		return 10 + 3*strings.Count(content, "pad ")
	})
	cfgPath := writeConfigWithServer(t, env, ls.srv.URL, "")
	specPath := writeLengthSpecFile(t, env.dir, "spec.json", map[string]any{
		"prefix":           "START:",
		"suffix":           ":END",
		"padding_unit":     "pad ",
		"target_tokens":    int64(100),
		"tolerance_tokens": int64(2),
		"max_repetitions":  int64(200),
		"max_probes":       int64(32),
		"max_characters":   int64(4096),
		"max_wall_seconds": int64(30),
	})
	outDir := filepath.Join(t.TempDir(), "prepared-out")
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	res := ExecutePrepareLength(context.Background(), PrepareLengthOptions{
		ConfigPath:    cfgPath,
		SpecPath:      specPath,
		OutDir:        outDir,
		LockPath:      lockPath,
		StatePath:     statePath,
		PreflightFn:   env.mockPreflight(),
		EnvironmentFn: mockEnvSnapshot,
	})
	if res.ExitCode != 0 || res.Status != "matched" || res.Completeness != "complete" || res.EvidenceDir == nil {
		t.Fatalf("ExecutePrepareLength failed: %+v", res)
	}

	selected := asMap(res.Details["selected"])
	reps, ok := strictInt64(selected["repetitions"])
	if !ok || reps != 30 {
		t.Fatalf("selected repetitions = %v, want 30 (probes=%#v)", selected["repetitions"], res.Details["probes"])
	}
	meas := asMap(selected["measurement"])
	if tok, ok := strictInt64(meas["input_tokens"]); !ok || tok != 100 {
		t.Fatalf("selected input_tokens = %v, want 100", meas["input_tokens"])
	}
	// Exponential + binary search trajectory for target=100 (reps=30): 0,1,2,4,8,16,32,24,28,30.
	probes := asMapSlice(res.Details["probes"])
	wantSeq := []int64{0, 1, 2, 4, 8, 16, 32, 24, 28, 30}
	if len(probes) != len(wantSeq) {
		t.Fatalf("probe count = %d, want %d (%#v)", len(probes), len(wantSeq), probes)
	}
	for i, wantRep := range wantSeq {
		if got, _ := strictInt64(probes[i]["repetitions"]); got != wantRep {
			t.Fatalf("probe[%d] rep = %d, want %d", i, got, wantRep)
		}
	}

	// Verify all 9 expected artifacts exist and preparation-manifest.json hashes all 8 non-manifest files.
	hashedNames := []string{
		"spec.json", "config.frozen.json", "service-binding.json",
		"service.props.json", "identity.json", "probes.json", "prompt.txt", "result.json",
	}
	manifestDoc, err := evidence.ReadJSONObject(filepath.Join(*res.EvidenceDir, "preparation-manifest.json"))
	if err != nil {
		t.Fatalf("read preparation-manifest.json: %v", err)
	}
	manifestFiles := asMap(manifestDoc["files"])
	if len(manifestFiles) != len(hashedNames) {
		t.Fatalf("manifest file count = %d, want %d (%v)", len(manifestFiles), len(hashedNames), manifestFiles)
	}
	for _, name := range hashedNames {
		p := filepath.Join(*res.EvidenceDir, name)
		sha, _, err := evidence.SHA256File(p)
		if err != nil {
			t.Fatalf("missing or unreadable %s: %v", name, err)
		}
		if asString(manifestFiles[name]) != sha {
			t.Fatalf("manifest hash mismatch for %s: got %v want %s", name, manifestFiles[name], sha)
		}
	}
	promptRaw, err := os.ReadFile(filepath.Join(*res.EvidenceDir, "prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantPrompt := "START:" + strings.Repeat("pad ", 30) + ":END"
	if string(promptRaw) != wantPrompt {
		t.Fatalf("prompt.txt mismatch: got len=%d want len=%d", len(promptRaw), len(wantPrompt))
	}
	resultDoc, err := evidence.ReadJSONObject(filepath.Join(*res.EvidenceDir, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, hasPrompt := resultDoc["prompt"]; hasPrompt {
		t.Fatalf("result.json must not embed raw prompt field")
	}
	if asString(resultDoc["scope"]) != lengthPrepareScope {
		t.Fatalf("unexpected scope: %v", resultDoc["scope"])
	}
}
