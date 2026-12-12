package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
)

func TestPrepareLengthLabAdapterTokenBudget(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	modelSHA, modelBytes, err := evidence.SHA256File(env.modelPath)
	if err != nil {
		t.Fatal(err)
	}
	tmplSHA, _, err := evidence.SHA256File(env.tmplPath)
	if err != nil {
		t.Fatal(err)
	}
	instanceID := "0123456789abcdef0123456789abcdef"
	var seq int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lab/v1/identity":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol":           evidence.LabProtocolVersion,
				"engine":             adapters.KVMemAdapterID,
				"build_id":           "kvmem-build-1",
				"server_instance_id": instanceID,
				"model":              map[string]any{"kind": "gguf", "sha256": modelSHA, "bytes": modelBytes},
				"template_sha256":    tmplSHA,
				"capabilities": map[string]any{
					"lifecycle": true, "request_id": true, "request_cancel": true,
					"effective_parameters": true, "token_budget": true,
				},
			})
		case "/lab/v1/lifecycle":
			seq++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol":           evidence.LabProtocolVersion,
				"server_instance_id": instanceID,
				"snapshot_seq":       seq,
				"active_total":       0,
				"poisoned":           false,
				"stages": map[string]any{
					"accepted_waiting": 0, "preparing": 0, "prefilling": 0,
					"decoding": 0, "output_draining": 0, "releasing": 0,
				},
				"requests": []any{},
			})
		case "/lab/v1/token-budget":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			content := ""
			if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
				if m, ok := msgs[0].(map[string]any); ok {
					content = asString(m["content"])
				}
			}
			inTok := int64(5 + 2*strings.Count(content, "ab"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol":               evidence.LabProtocolVersion,
				"server_instance_id":     instanceID,
				"input_tokens":           inTok,
				"context_size":           int64(4096),
				"template_sha256":        tmplSHA,
				"template_prompt_sha256": evidence.SHA256Bytes([]byte(content)),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	cfg, err := evidence.ReadJSONObject(env.configPath)
	if err != nil {
		t.Fatal(err)
	}
	binSHA, binBytes, err := evidence.SHA256File(env.binPath)
	if err != nil {
		t.Fatal(err)
	}
	_, tmplBytes, err := evidence.SHA256File(env.tmplPath)
	if err != nil {
		t.Fatal(err)
	}
	winModel := `C:\lab\model.gguf`
	winBin := `C:\lab\kvmem.exe`
	winTmpl := `C:\lab\chat.jinja`
	asMap(cfg["endpoint"])["url"] = srv.URL
	asMap(cfg["engine"])["adapter"] = adapters.KVMemAdapterID
	asMap(cfg["engine"])["release"] = "kvmem-build-1"
	asMap(cfg["engine"])["binary_path"] = winBin
	asMap(cfg["engine"])["binary_sha256"] = binSHA
	asMap(cfg["engine"])["working_directory"] = `C:\lab`
	asMap(cfg["engine"])["asset_manifest"] = []any{
		map[string]any{"path": winModel, "role": "model", "sha256": modelSHA, "bytes": modelBytes},
		map[string]any{"path": winBin, "role": "engine", "sha256": binSHA, "bytes": binBytes},
		map[string]any{"path": winTmpl, "role": "template", "sha256": tmplSHA, "bytes": tmplBytes},
	}
	asMap(cfg["model"])["local_path"] = winModel
	asMap(cfg["model"])["template_path"] = winTmpl
	asMap(cfg["model"])["template_sha256"] = tmplSHA
	asMap(cfg["model"])["kind"] = "gguf"
	asMap(cfg["model"])["sha256"] = modelSHA
	asMap(cfg["model"])["bytes"] = modelBytes
	rawCfg, _ := canonicaljson.MarshalCompact(cfg)
	cfgPath := filepath.Join(env.dir, "kvmem-config.json")
	if err := os.WriteFile(cfgPath, rawCfg, 0o644); err != nil {
		t.Fatal(err)
	}
	specPath := writeLengthSpecFile(t, env.dir, "lab-spec.json", map[string]any{
		"prefix": "Q:", "suffix": "?", "padding_unit": "ab",
		"target_tokens": int64(25), "tolerance_tokens": int64(0),
		"max_repetitions": int64(50), "max_probes": int64(32),
		"max_characters": int64(1024), "max_wall_seconds": int64(30),
	})
	outDir := filepath.Join(t.TempDir(), "lab-out")
	res := ExecutePrepareLength(context.Background(), PrepareLengthOptions{
		ConfigPath:    cfgPath,
		SpecPath:      specPath,
		OutDir:        outDir,
		LockPath:      filepath.Join(env.lockDir, hostlock.LockFileName),
		StatePath:     filepath.Join(env.lockDir, hostlock.StateFileName),
		PreflightFn:   env.mockPreflight(),
		EnvironmentFn: mockEnvSnapshot,
	})
	if res.ExitCode != 0 || res.Status != "matched" {
		t.Fatalf("lab prepare-length failed: %+v", res)
	}
	meas := asMap(asMap(res.Details["selected"])["measurement"])
	if asString(meas["source"]) != "/lab/v1/token-budget" {
		t.Fatalf("measurement source = %v, want /lab/v1/token-budget", meas["source"])
	}
}

func TestPrepareLengthRawPathSymlinkSemantics(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	ls := newLengthPrismServer(t, env.modelPath, func(content string) int {
		return 8 + strings.Count(content, "x")
	})
	cfgPath := writeConfigWithServer(t, env, ls.srv.URL, "")

	// Place spec inside a directory with leading and internal spaces, reached via symlink + "..".
	base := t.TempDir()
	spacedDir := filepath.Join(base, " real dir")
	nested := filepath.Join(spacedDir, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLengthSpecFile(t, spacedDir, "spec.json", map[string]any{
		"prefix": "p", "suffix": "s", "padding_unit": "x",
		"target_tokens": int64(12), "tolerance_tokens": int64(0),
		"max_repetitions": int64(20), "max_probes": int64(16),
		"max_characters": int64(256), "max_wall_seconds": int64(30),
	})
	sym := filepath.Join(base, "link-to-nested")
	if err := os.Symlink(nested, sym); err != nil {
		t.Fatal(err)
	}
	// If filepath.Clean ran before resolving symlinks, link-to-nested/../spec.json would wrongly look in base/spec.json!
	rawSpecPath := evidence.JoinRaw(sym, "../spec.json")
	rawOutDir := evidence.JoinRaw(sym, "../ out dir")

	res := ExecutePrepareLength(context.Background(), PrepareLengthOptions{
		ConfigPath:    cfgPath,
		SpecPath:      rawSpecPath,
		OutDir:        rawOutDir,
		LockPath:      filepath.Join(env.lockDir, hostlock.LockFileName),
		StatePath:     filepath.Join(env.lockDir, hostlock.StateFileName),
		PreflightFn:   env.mockPreflight(),
		EnvironmentFn: mockEnvSnapshot,
		ProcessStartTicksFn: func(pid int) (int64, error) {
			return platforms.ProcessStartTicks(pid)
		},
	})
	if res.ExitCode != 0 || res.Status != "matched" || res.EvidenceDir == nil {
		t.Fatalf("raw symlink path prepare-length failed: %+v", res)
	}
	if !strings.HasSuffix(*res.EvidenceDir, " out dir") {
		t.Fatalf("expected raw spaces preserved in output dir, got %q", *res.EvidenceDir)
	}
}
