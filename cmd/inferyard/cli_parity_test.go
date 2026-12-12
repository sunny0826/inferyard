package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func buildGoCLI(t *testing.T, root string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "inferyard")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/inferyard")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build go inferyard failed: %v\n%s", err, out)
	}
	return bin
}

func runCLI(t *testing.T, dir string, env []string, name string, args ...string) (int, []byte, []byte) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("exec %s %v failed: %v", name, args, err)
		}
	}
	return code, []byte(stdout.String()), []byte(stderr.String())
}

func canonicalizeJSON(t *testing.T, label string, raw []byte) string {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("%s invalid JSON: %v\nraw: %s", label, err, raw)
	}
	out, err := canonicaljson.MarshalCompact(val)
	if err != nil {
		t.Fatalf("%s canonical marshal: %v", label, err)
	}
	return string(out)
}

func canonicalJSONStringBody(t *testing.T, s string) string {
	t.Helper()
	out, err := canonicaljson.MarshalCompact(s)
	if err != nil {
		t.Fatalf("canonical marshal %q: %v", s, err)
	}
	return string(out[1 : len(out)-1])
}

func TestW1aCLICommandsAndContracts(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	authPath := filepath.Join(t.TempDir(), "auth.json")
	hwPath := filepath.Join(t.TempDir(), "hw.json")
	if err := os.WriteFile(hwPath, []byte(`{"platform":"Darwin","backend":"metal","ram_total_bytes":68719476736}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"INFERYARD_AUTH_PATH="+authPath,
		"INFERYARD_CATALOG_CACHE_DIR="+filepath.Join(t.TempDir(), "empty-cache"),
		"INFERYARD_BUNDLED_CATALOG_PATH=",
	)

	// 1. Read-only & community commands emit valid canonical JSON envelopes.
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantCmd    string
		wantStatus string
	}{
		{"bundles_list", []string{"bundles", "list"}, 0, "bundles list", "listed"},
		{"bundles_verify", []string{"bundles", "verify"}, 0, "bundles verify", "verified"},
		{"catalogue_methods", []string{"catalogue", "--kind", "methods"}, 0, "catalogue", "listed"},
		{"catalogue_metrics", []string{"catalogue", "--kind", "metrics"}, 0, "catalogue", "listed"},
		{"catalogue_components", []string{"catalogue", "--kind", "components"}, 0, "catalogue", "listed"},
		{"catalog_verify", []string{"catalog", "verify", "--models-dir", filepath.Join(root, "models")}, 0, "catalog verify", "verified"},
		{"catalog_pending_darwin", []string{"catalog", "pending", "--platform", "Darwin", "--suite", "zh-core", "--models-dir", filepath.Join(root, "models")}, 0, "catalog pending", "listed"},
		{"catalog_recommend_hw", []string{"catalog", "recommend", "--hardware-json", hwPath, "--models-dir", filepath.Join(root, "models")}, 0, "catalog recommend", "recommended"},
		{"auth_status_unauth", []string{"auth", "status"}, 0, "auth status", "unauthenticated"},
		{"auth_logout_missing", []string{"auth", "logout"}, 0, "auth logout", "logged_out"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runCLI(t, root, env, goBin, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit=%d want %d (stderr=%s out=%s)", code, tc.wantCode, stderr, out)
			}
			_ = canonicalizeJSON(t, tc.name, out)
			doc := decodeJSONMap(t, tc.name, out)
			if doc["command"] != tc.wantCmd || doc["status"] != tc.wantStatus {
				t.Errorf("%s envelope command=%v status=%v, want %q/%q\nraw=%s", tc.name, doc["command"], doc["status"], tc.wantCmd, tc.wantStatus, out)
			}
			if doc["details"] == nil {
				t.Errorf("%s expected non-nil details: %s", tc.name, out)
			}
		})
	}

	// 2. --schema matches schemas/*.schema.json + exit 2 on unknown schema.
	for _, sName := range []string{"bundle", "model_catalog"} {
		t.Run("schema_"+sName, func(t *testing.T) {
			code, out, stderr := runCLI(t, root, env, goBin, "--schema", sName)
			if code != 0 {
				t.Fatalf("schema %s exit=%d stderr=%s", sName, code, stderr)
			}
			diskRaw, err := os.ReadFile(filepath.Join(root, "schemas", sName+".schema.json"))
			if err != nil {
				t.Fatalf("read schemas/%s.schema.json: %v", sName, err)
			}
			if canonicalizeJSON(t, "cli schema", out) != canonicalizeJSON(t, "disk schema", diskRaw) {
				t.Errorf("schema %s differs from schemas/%s.schema.json", sName, sName)
			}
		})
	}
	if code, _, _ := runCLI(t, root, env, goBin, "--schema", "nonexistent"); code != 2 {
		t.Errorf("unknown --schema exit=%d, want 2", code)
	}

	// 3. submit --dry-run (7/13 pass_rate rounding -> 0.538462) and >280 UTF-16 note rejection.
	runDir := writeMinimalSealedRunForParity(t)
	submitArgs := []string{"submit", "--run", runDir, "--visibility", "anonymous", "--models-dir", filepath.Join(root, "models"), "--dry-run"}
	goCode, goOut, goErr := runCLI(t, root, env, goBin, submitArgs...)
	if goCode != 0 {
		t.Fatalf("submit dry-run exit=%d (%s) out=%s", goCode, goErr, goOut)
	}
	canonSubmit := canonicalizeJSON(t, "submit", goOut)
	if !strings.Contains(canonSubmit, `"pass_rate":0.538462`) {
		t.Errorf("expected 7/13 pass_rate rounded to 0.538462 in submit payload: %s", canonSubmit)
	}
	longNoteArgs := append(append([]string{}, submitArgs...), "--note", strings.Repeat("😀", 141))
	if code, out, _ := runCLI(t, root, env, goBin, longNoteArgs...); code != 2 || !strings.Contains(string(out), `"invalid_input"`) {
		t.Errorf(">280 UTF-16 note: code=%d out=%s, want 2/invalid_input", code, out)
	}

	// 4. catalog build-bundle writes bundle, matching sha256, and meta JSON.
	outDir := t.TempDir()
	goBundle := filepath.Join(outDir, "go.bundle.json")
	goSHA := filepath.Join(outDir, "go.bundle.json.sha256")
	goMeta := filepath.Join(outDir, "go.meta.json")
	buildCode, _, buildErr := runCLI(t, root, env, goBin,
		"catalog", "build-bundle",
		"--models-dir", filepath.Join(root, "models"),
		"--out", goBundle,
		"--sha256-out", goSHA,
		"--meta-out", goMeta,
		"--source-commit", "deadbeef",
	)
	if buildCode != 0 {
		t.Fatalf("catalog build-bundle exit=%d: %s", buildCode, buildErr)
	}
	rawBuilt, err := os.ReadFile(goBundle)
	if err != nil || len(rawBuilt) == 0 {
		t.Fatalf("read built bundle: err=%v len=%d", err, len(rawBuilt))
	}
	sum := sha256.Sum256(rawBuilt)
	shaRaw, err := os.ReadFile(goSHA)
	if err != nil || !strings.Contains(string(shaRaw), hex.EncodeToString(sum[:])) {
		t.Errorf("sha256 mismatch: err=%v raw=%q", err, shaRaw)
	}
	metaRaw, err := os.ReadFile(goMeta)
	if err != nil || !strings.Contains(string(metaRaw), `"deadbeef"`) {
		t.Errorf("meta missing source_commit deadbeef: err=%v raw=%s", err, metaRaw)
	}

	// 5. Default local hardware probe (`catalog recommend --only-compatible --models-dir models`).
	t.Run("catalog_recommend_default_local_hardware", func(t *testing.T) {
		code, out, stderr := runCLI(t, root, env, goBin, "catalog", "recommend", "--only-compatible", "--models-dir", "models")
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, stderr)
		}
		var doc struct {
			Details struct {
				Hardware struct {
					Platform      string `json:"platform"`
					Backend       string `json:"backend"`
					RAMTotalBytes int64  `json:"ram_total_bytes"`
				} `json:"hardware"`
				Stats struct {
					CompatibleCount int `json:"compatible_count"`
				} `json:"stats"`
			} `json:"details"`
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Details.Hardware.Platform == "" || doc.Details.Hardware.RAMTotalBytes <= 0 {
			t.Errorf("unexpected default hardware probe: %+v", doc.Details.Hardware)
		}
	})

	// 6. Relative & symlinked --models-dir canonicalize identically to absolute path.
	t.Run("catalog_verify_relative_and_symlink_models_dir", func(t *testing.T) {
		absCode, absOut, absErr := runCLI(t, root, env, goBin, "catalog", "verify", "--models-dir", filepath.Join(root, "models"))
		if absCode != 0 {
			t.Fatalf("abs verify exit=%d: %s", absCode, absErr)
		}
		want := canonicalizeJSON(t, "abs verify", absOut)

		relCode, relOut, relErr := runCLI(t, root, env, goBin, "catalog", "verify", "--models-dir", "models")
		if relCode != 0 {
			t.Fatalf("rel verify exit=%d: %s", relCode, relErr)
		}
		if got := canonicalizeJSON(t, "rel verify", relOut); got != want {
			t.Errorf("relative models_dir mismatch:\nGOT: %s\nWANT: %s", got, want)
		}

		symDir := filepath.Join(t.TempDir(), "models-link")
		if err := os.Symlink(filepath.Join(root, "models"), symDir); err == nil {
			symCode, symOut, symErr := runCLI(t, root, env, goBin, "catalog", "verify", "--models-dir", symDir)
			if symCode != 0 {
				t.Fatalf("symlink verify exit=%d: %s", symCode, symErr)
			}
			if got := canonicalizeJSON(t, "sym verify", symOut); got != want {
				t.Errorf("symlink models_dir mismatch:\nGOT: %s\nWANT: %s", got, want)
			}
		}
	})

	// 7. Duplicate artifact_id corrupt evidence file is caught before map overwrite.
	t.Run("catalog_verify_catches_duplicate_corrupt_evidence", func(t *testing.T) {
		copyRoot := filepath.Join(t.TempDir(), "models")
		evCopyDir := filepath.Join(copyRoot, "evidence")
		if err := os.MkdirAll(evCopyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		catRaw, err := os.ReadFile(filepath.Join(root, "models", "catalog.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copyRoot, "catalog.json"), catRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Join(root, "models", "evidence"))
		if err != nil {
			t.Fatal(err)
		}
		var firstRaw []byte
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(root, "models", "evidence", ent.Name()))
			if readErr != nil {
				t.Fatal(readErr)
			}
			if firstRaw == nil {
				firstRaw = raw
			}
			if err := os.WriteFile(filepath.Join(evCopyDir, ent.Name()), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var corrupt map[string]any
		if err := json.Unmarshal(firstRaw, &corrupt); err != nil {
			t.Fatal(err)
		}
		corrupt["schema_version"] = 2
		corruptRaw, _ := json.Marshal(corrupt)
		if err := os.WriteFile(filepath.Join(evCopyDir, "000-extra.json"), corruptRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, _ := runCLI(t, root, env, goBin, "catalog", "verify", "--models-dir", copyRoot)
		if code != 2 {
			t.Fatalf("duplicate corrupt evidence exit=%d, want 2; out=%s", code, out)
		}
		text := string(out)
		if !strings.Contains(text, "duplicate artifact_id") || !strings.Contains(text, "schema_version") {
			t.Errorf("expected duplicate + schema_version errors, got: %s", text)
		}
	})

	// 8. Enum validation exits 2; --help across subcommands exits 0.
	t.Run("flag_enums_and_help_exit_codes", func(t *testing.T) {
		for _, badArgs := range [][]string{
			{"bundles"},
			{"catalog"},
			{"auth"},
			{"catalog", "list", "--intent", "balnced"},
			{"catalog", "recommend", "--curation", "invalid"},
		} {
			if code, out, _ := runCLI(t, root, env, goBin, badArgs...); code != 2 {
				t.Errorf("%v exit=%d, want 2; out=%s", badArgs, code, out)
			}
		}
		for _, helpArgs := range [][]string{
			{"bundles", "--help"},
			{"bundles", "verify", "--help"},
			{"bundles", "verify", "benchmarks", "--help"},
			{"catalog", "--help"},
			{"catalog", "pending", "--help"},
			{"auth", "--help"},
			{"submit", "--help"},
		} {
			if code, _, stderr := runCLI(t, root, env, goBin, helpArgs...); code != 0 {
				t.Errorf("%v exit=%d, want 0; stderr=%s", helpArgs, code, stderr)
			}
		}
	})
}

func writeMinimalSealedRunForParity(t *testing.T) string {
	t.Helper()
	runDir := t.TempDir()
	reportDir := filepath.Join(runDir, "report")
	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		t.Fatal(err)
	}
	studioDoc := map[string]any{
		"schema_version": 3,
		"kind":           "studio-report.v1",
		"runs": []any{
			map[string]any{
				"source":     map[string]any{"run_id": "run-parity-7-13", "path": runDir},
				"model":      "Qwen3-8B-Q4_K_M.gguf",
				"diagnostic": false,
				"facets":     map[string]any{"bundle_label": "zh-core · 3.1.0", "scorer_version": "phase2.v3", "reasoning_mode": "on"},
				"profile": map[string]any{
					"engine":  map[string]any{"family": "llama-cpp", "adapter": "llama-cpp", "backend": "metal"},
					"machine": map[string]any{"cpu": "Apple M3 Max", "memory_total_bytes": int64(64) * 1024 * 1024 * 1024},
				},
				"dashboard": map[string]any{
					"quality":                map[string]any{"numerator": 7, "denominator": 13, "excluded": 0, "complete": true, "reason": nil},
					"throughput":             map[string]any{"decode_tokens_per_second": 42.5},
					"sampled_peak_rss_bytes": 5368709120,
				},
			},
		},
	}
	studioRaw, _ := json.Marshal(studioDoc)
	if err := os.WriteFile(filepath.Join(reportDir, "studio.json"), studioRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	eventsRaw := []byte("{}\n")
	if err := os.WriteFile(filepath.Join(runDir, "events.jsonl"), eventsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(eventsRaw)
	manifest := map[string]any{
		"schema_version": 3,
		"run_id":         "run-parity-7-13",
		"sealed":         true,
		"files": map[string]any{
			"events.jsonl": map[string]any{
				"sha256":  hex.EncodeToString(sum[:]),
				"bytes":   len(eventsRaw),
				"derived": false,
			},
		},
	}
	manRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(runDir, "manifest.json"), manRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	return runDir
}
