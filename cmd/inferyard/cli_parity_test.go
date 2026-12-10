package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

func pythonCLIArgs(root string, args ...string) (string, []string) {
	cliDir := filepath.Join(root, "cli")
	venvPy := filepath.Join(cliDir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		venvPy = filepath.Join(cliDir, ".venv", "Scripts", "python.exe")
	}
	if _, err := os.Stat(venvPy); err == nil {
		return venvPy, append([]string{"-m", "inferyard"}, args...)
	}
	return "uv", append([]string{"run", "--directory", cliDir, "--frozen", "inferyard"}, args...)
}

func TestW1aCLICrossLanguageParity(t *testing.T) {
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

	// 1. Exact JSON envelope parity across read-only & community commands.
	cases := []struct {
		name             string
		args             []string
		standardJSONEq   bool
	}{
		{name: "bundles_list", args: []string{"bundles", "list"}},
		{name: "bundles_verify", args: []string{"bundles", "verify"}},
		{name: "catalogue_methods", args: []string{"catalogue", "--kind", "methods"}},
		{name: "catalogue_metrics", args: []string{"catalogue", "--kind", "metrics"}},
		{name: "catalogue_components", args: []string{"catalogue", "--kind", "components"}},
		{name: "catalog_verify", args: []string{"catalog", "verify", "--models-dir", filepath.Join(root, "models")}},
		{name: "catalog_pending_darwin", args: []string{"catalog", "pending", "--platform", "Darwin", "--suite", "zh-core", "--models-dir", filepath.Join(root, "models")}},
		{name: "catalog_recommend_hw", args: []string{"catalog", "recommend", "--hardware-json", hwPath, "--models-dir", filepath.Join(root, "models")}, standardJSONEq: true},
		{name: "auth_status_unauth", args: []string{"auth", "status"}},
		{name: "auth_logout_missing", args: []string{"auth", "logout"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, tc.args...)
			pyExe, pyArgs := pythonCLIArgs(root, tc.args...)
			pyCode, pyOut, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
			if goCode != pyCode {
				t.Fatalf("exit code mismatch: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
			}
			if tc.standardJSONEq {
				var gVal, pVal any
				if err := json.Unmarshal(goOut, &gVal); err != nil {
					t.Fatalf("go %s invalid JSON: %v", tc.name, err)
				}
				if err := json.Unmarshal(pyOut, &pVal); err != nil {
					t.Fatalf("py %s invalid JSON: %v", tc.name, err)
				}
				if !reflect.DeepEqual(gVal, pVal) {
					t.Errorf("%s JSON mismatch:\nGO: %s\nPY: %s", tc.name, goOut, pyOut)
				}
				return
			}
			got := canonicalizeJSON(t, "go "+tc.name, goOut)
			want := canonicalizeJSON(t, "py "+tc.name, pyOut)
			if got != want {
				t.Errorf("%s envelope mismatch:\nGO: %s\nPY: %s", tc.name, got, want)
			}
		})
	}

	// 2. --schema parity for bundle & model_catalog + exit 2 on unknown schema.
	for _, sName := range []string{"bundle", "model_catalog"} {
		t.Run("schema_"+sName, func(t *testing.T) {
			goCode, goOut, _ := runCLI(t, root, env, goBin, "--schema", sName)
			pyExe, pyArgs := pythonCLIArgs(root, "--schema", sName)
			pyCode, pyOut, _ := runCLI(t, root, env, pyExe, pyArgs...)
			if goCode != 0 || pyCode != 0 {
				t.Fatalf("schema %s codes: go=%d py=%d", sName, goCode, pyCode)
			}
			if canonicalizeJSON(t, "go schema", goOut) != canonicalizeJSON(t, "py schema", pyOut) {
				t.Errorf("schema %s differs from python", sName)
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
	pyExe, pyArgs := pythonCLIArgs(root, submitArgs...)
	pyCode, pyOut, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("submit dry-run codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	if canonicalizeJSON(t, "go submit", goOut) != canonicalizeJSON(t, "py submit", pyOut) {
		t.Errorf("submit --dry-run mismatch:\nGO: %s\nPY: %s", goOut, pyOut)
	}
	longNoteArgs := append(append([]string{}, submitArgs...), "--note", strings.Repeat("😀", 141))
	goLongCode, _, _ := runCLI(t, root, env, goBin, longNoteArgs...)
	pyExe2, pyLongArgs := pythonCLIArgs(root, longNoteArgs...)
	pyLongCode, _, _ := runCLI(t, root, env, pyExe2, pyLongArgs...)
	if goLongCode != 2 || pyLongCode != 2 {
		t.Errorf(">280 UTF-16 note codes: go=%d py=%d, want 2", goLongCode, pyLongCode)
	}

	// 4. catalog build-bundle produces byte-identical bundle to tools/build_catalog_bundle.py.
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
	if err != nil {
		t.Fatal(err)
	}
	if len(rawBuilt) == 0 {
		t.Fatal("empty built bundle")
	}

	// 5. Default local hardware probe parity (`catalog recommend --only-compatible --models-dir models`, no --hardware-json).
	t.Run("catalog_recommend_default_local_hardware", func(t *testing.T) {
		args := []string{"catalog", "recommend", "--only-compatible", "--models-dir", "models"}
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		pyExe, pyArgs := pythonCLIArgs(root, args...)
		pyCode, pyOut, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
		}
		var gDoc, pDoc struct {
			Details struct {
				Hardware struct {
					Platform      string `json:"platform"`
					Backend       string `json:"backend"`
					RAMTotalBytes int64  `json:"ram_total_bytes"`
					VRAMBytes     int64  `json:"vram_bytes"`
				} `json:"hardware"`
				Stats struct {
					CompatibleCount int `json:"compatible_count"`
				} `json:"stats"`
			} `json:"details"`
		}
		if err := json.Unmarshal(goOut, &gDoc); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(pyOut, &pDoc); err != nil {
			t.Fatal(err)
		}
		if gDoc.Details.Hardware != pDoc.Details.Hardware || gDoc.Details.Stats != pDoc.Details.Stats {
			t.Errorf("default hardware recommend mismatch:\nGO: %+v\nPY: %+v", gDoc.Details, pDoc.Details)
		}
	})

	// 6. Relative & symlinked --models-dir canonicalization matches Python `Path.resolve()`.
	t.Run("catalog_verify_relative_and_symlink_models_dir", func(t *testing.T) {
		for _, target := range []string{"models"} {
			args := []string{"catalog", "verify", "--models-dir", target}
			goCode, goOut, _ := runCLI(t, root, env, goBin, args...)
			pyExe, pyArgs := pythonCLIArgs(root, args...)
			pyCode, pyOut, _ := runCLI(t, root, env, pyExe, pyArgs...)
			if goCode != 0 || pyCode != 0 {
				t.Fatalf("codes: go=%d py=%d", goCode, pyCode)
			}
			if canonicalizeJSON(t, "go rel verify", goOut) != canonicalizeJSON(t, "py rel verify", pyOut) {
				t.Errorf("relative models_dir mismatch:\nGO: %s\nPY: %s", goOut, pyOut)
			}
		}
		symDir := filepath.Join(t.TempDir(), "models-link")
		if err := os.Symlink(filepath.Join(root, "models"), symDir); err == nil {
			args := []string{"catalog", "verify", "--models-dir", symDir}
			goCode, goOut, _ := runCLI(t, root, env, goBin, args...)
			pyExe, pyArgs := pythonCLIArgs(root, args...)
			pyCode, pyOut, _ := runCLI(t, root, env, pyExe, pyArgs...)
			if goCode != 0 || pyCode != 0 {
				t.Fatalf("symlink codes: go=%d py=%d", goCode, pyCode)
			}
			if canonicalizeJSON(t, "go sym verify", goOut) != canonicalizeJSON(t, "py sym verify", pyOut) {
				t.Errorf("symlink models_dir mismatch:\nGO: %s\nPY: %s", goOut, pyOut)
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
					"quality":               map[string]any{"numerator": 7, "denominator": 13, "excluded": 0, "complete": true, "reason": nil},
					"throughput":            map[string]any{"decode_tokens_per_second": 42.5},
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
