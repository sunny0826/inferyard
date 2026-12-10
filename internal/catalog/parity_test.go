package catalog

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type catalogParityCase struct {
	Name         string                   `json:"name"`
	HardwareJSON json.RawMessage          `json:"hardware"`
	Options      catalogParityCaseOptions `json:"options"`
}

type catalogParityCaseOptions struct {
	Intent         string `json:"intent"`
	Curation       string `json:"curation"`
	Engine         string `json:"engine"`
	OnlyCompatible bool   `json:"only_compatible"`
}

const pythonRecommendParityDriver = `
import json, sys
from pathlib import Path
from inferyard.catalog.fit import recommend_catalog
from inferyard.catalog.loader import load_catalog

payload = json.loads(sys.stdin.read())
cat = load_catalog(models_dir=Path(payload["models_dir"]), use_cache=False)
out = {}
for case in payload["cases"]:
    hw = case["hardware"]
    if isinstance(hw, dict) and isinstance(hw.get("hardware"), dict):
        hw = hw["hardware"]
    opts = case["options"]
    out[case["name"]] = recommend_catalog(
        cat, hw,
        intent=opts.get("intent") or "all",
        curation=opts.get("curation") or "all",
        engine=opts.get("engine") or "all",
        only_compatible=bool(opts.get("only_compatible", False)),
    )
sys.stdout.write(json.dumps(out))
`

func runPythonCLI(t *testing.T, repoRoot string, stdin []byte, args ...string) []byte {
	t.Helper()
	project := filepath.Join(repoRoot, "cli")
	var cmd *exec.Cmd
	for _, rel := range []string{filepath.Join(".venv", "bin", "python"), filepath.Join(".venv", "Scripts", "python.exe")} {
		cand := filepath.Join(project, rel)
		if _, statErr := os.Stat(cand); statErr == nil {
			cmd = exec.CommandContext(t.Context(), cand, args...)
			break
		}
	}
	if cmd == nil {
		uv, err := exec.LookPath("uv")
		if err != nil {
			t.Skip("python venv or uv required for cross-language parity test")
		}
		uvArgs := append([]string{"run", "--project", project, "--frozen", "python"}, args...)
		cmd = exec.CommandContext(t.Context(), uv, uvArgs...)
	}
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	stdout, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			t.Fatalf("python parity runner failed: %v\nstderr: %s", err, exitErr.Stderr)
		}
		t.Fatalf("python parity runner failed: %v", err)
	}
	return stdout
}

func parityCases() []catalogParityCase {
	return []catalogParityCase{
		{
			Name: "apple_m3_max_64gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Darwin","architecture":"arm64","os_version":"15.4","apple_silicon":true,
				"memory_total_bytes":68719476736,"memory_available_bytes":51539607552,
				"models_disk_free_bytes":549755813888,
				"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}
			}`),
		},
		{
			Name: "apple_m2_16gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Darwin","architecture":"arm64","os_version":"15.2","apple_silicon":true,
				"memory_total_bytes":17179869184,"memory_available_bytes":11811160064,
				"models_disk_free_bytes":107374182400,
				"gpu":{"devices":[{"vendor":"Apple","name":"Apple M2","metal_supported":true}]}
			}`),
		},
		{
			Name: "linux_rtx4090_24gb_64gb_ram",
			HardwareJSON: json.RawMessage(`{
				"platform":"Linux","architecture":"amd64",
				"memory_total_bytes":68719476736,"memory_available_bytes":55834574848,
				"disk_free_bytes":1099511627776,
				"gpu":{"devices":[{"vendor":"NVIDIA","name":"NVIDIA GeForce RTX 4090","memory_total_bytes":25769803776,"compute_capability":"8.9"}]}
			}`),
		},
		{
			Name: "windows_rtx3060_12gb_32gb_ram",
			HardwareJSON: json.RawMessage(`{
				"platform":"Windows","architecture":"amd64",
				"memory_total_bytes":34359738368,"memory_available_bytes":25769803776,
				"models_disk_free_bytes":536870912000,
				"gpu":{"devices":[{"vendor":"NVIDIA","name":"NVIDIA GeForce RTX 3060","memory_total_bytes":12884901888,"compute_capability":"8.6"}]}
			}`),
		},
		{
			Name: "linux_amd_radeon_16gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Linux","architecture":"amd64",
				"memory_total_bytes":68719476736,"memory_available_bytes":53687091200,
				"disk_free_bytes":549755813888,
				"gpu":{"devices":[{"vendor":"AMD","name":"AMD Radeon RX 7800 XT","memory_total_bytes":17179869184,"arch_family":"gfx1101"}]}
			}`),
		},
		{
			Name: "linux_cpu_only_32gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Linux","architecture":"amd64",
				"memory_total_bytes":34359738368,"memory_available_bytes":27917287424,
				"disk_free_bytes":214748364800,
				"gpu":{"devices":[]}
			}`),
		},
		{
			Name: "linux_rtx4090_fast_compatible_filter",
			HardwareJSON: json.RawMessage(`{
				"hardware":{
					"platform":"Linux","architecture":"amd64",
					"memory_total_bytes":68719476736,"disk_free_bytes":214748364800,
					"gpu":{"devices":[{"vendor":"NVIDIA","name":"NVIDIA GeForce RTX 4090","memory_total_bytes":25769803776,"compute_capability":"8.9"}]}
				}
			}`),
			Options: catalogParityCaseOptions{Intent: "fast", Curation: "verified", OnlyCompatible: true},
		},
		{
			Name: "windows_low_disk_and_old_nvidia_fallback",
			HardwareJSON: json.RawMessage(`{
				"platform":"Windows","architecture":"amd64",
				"memory_total_bytes":68719476736,"disk_free_bytes":10737418240,
				"gpu":{"devices":[{"vendor":"NVIDIA","name":"GTX 1080 Ti","memory_total_bytes":11811160064,"compute_capability":"6.1"}]}
			}`),
		},
		{
			Name: "apple_m3_max_64gb_mlx_filter",
			HardwareJSON: json.RawMessage(`{
				"platform":"Darwin","architecture":"arm64","os_version":"15.4","apple_silicon":true,
				"memory_total_bytes":68719476736,"memory_available_bytes":51539607552,
				"models_disk_free_bytes":549755813888,
				"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}
			}`),
			Options: catalogParityCaseOptions{Engine: "mlx-lm", OnlyCompatible: true},
		},
	}
}

func TestRecommendationCrossLanguageParity(t *testing.T) {
	modelsDir := FindRepoModelsDir()
	if modelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(modelsDir)
	cases := parityCases()
	inputBytes := mustMarshal(t, map[string]any{"models_dir": modelsDir, "cases": cases})
	stdout := runPythonCLI(t, repoRoot, inputBytes, "-c", pythonRecommendParityDriver)
	var pyResults map[string]RecommendationSnapshot
	if err := json.Unmarshal(stdout, &pyResults); err != nil {
		t.Fatalf("decode python parity output: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			want, ok := pyResults[tc.Name]
			if !ok {
				t.Fatalf("missing python parity result for %s", tc.Name)
			}
			got, err := BuildRecommendationSnapshot(modelsDir, tc.HardwareJSON, RecommendOptions{
				Intent:         tc.Options.Intent,
				Curation:       tc.Options.Curation,
				Engine:         tc.Options.Engine,
				OnlyCompatible: tc.Options.OnlyCompatible,
			})
			if err != nil {
				t.Fatalf("BuildRecommendationSnapshot(%s): %v", tc.Name, err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("[%s] snapshot mismatch:\n got=%+v\nwant=%+v", tc.Name, got, want)
			}
		})
	}
}

func TestVerifyPendingAndBuildBundleCrossLanguageParity(t *testing.T) {
	modelsDir := FindRepoModelsDir()
	if modelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(modelsDir)

	t.Run("verify parity with inferyard catalog verify", func(t *testing.T) {
		got, err := VerifyModelsDir(modelsDir)
		if err != nil {
			t.Fatalf("VerifyModelsDir: %v", err)
		}
		stdout := runPythonCLI(t, repoRoot, nil, "-m", "inferyard", "catalog", "verify", "--models-dir", modelsDir)
		var env struct {
			Status  string       `json:"status"`
			Details VerifyReport `json:"details"`
		}
		if err := json.Unmarshal(stdout, &env); err != nil {
			t.Fatalf("decode python verify: %v", err)
		}
		if env.Status != "verified" || len(got.Errors) != 0 || !reflect.DeepEqual(got, env.Details) {
			t.Fatalf("verify mismatch:\n got=%+v\nwant=%+v (status=%s)", got, env.Details, env.Status)
		}
	})

	t.Run("pending parity across platforms and suites", func(t *testing.T) {
		for _, tc := range []struct {
			platform string
			suite    string
		}{
			{"Darwin", "zh-core"},
			{"Windows", "zh-core"},
			{"Linux", "zh-core"},
			{"", "zh-core"},
			{"Windows", "zh-smoke"},
		} {
			got, err := ListPending(modelsDir, tc.platform, tc.suite)
			if err != nil {
				t.Fatalf("ListPending(%q, %q): %v", tc.platform, tc.suite, err)
			}
			args := []string{"-m", "inferyard", "catalog", "pending", "--models-dir", modelsDir, "--suite", tc.suite}
			if tc.platform != "" {
				args = append(args, "--platform", tc.platform)
			}
			stdout := runPythonCLI(t, repoRoot, nil, args...)
			var env struct {
				Details PendingReport `json:"details"`
			}
			if err := json.Unmarshal(stdout, &env); err != nil {
				t.Fatalf("decode python pending: %v", err)
			}
			if !reflect.DeepEqual(got, env.Details) {
				t.Fatalf("pending(%q,%q) mismatch:\n got count=%d first=%+v\nwant count=%d first=%+v",
					tc.platform, tc.suite, got.Count, got.Pending[:min(1, len(got.Pending))],
					env.Details.Count, env.Details.Pending[:min(1, len(env.Details.Pending))])
			}
		}
	})

	t.Run("build_catalog_bundle exact JSON and SHA-256 parity", func(t *testing.T) {
		tmp := t.TempDir()
		pyOut := filepath.Join(tmp, "py", "catalog.bundle.json")
		pySHA := filepath.Join(tmp, "py", "catalog.bundle.json.sha256")
		pyMeta := filepath.Join(tmp, "py", "catalog-meta.json")
		_ = runPythonCLI(t, repoRoot, nil, filepath.Join(repoRoot, "tools", "build_catalog_bundle.py"),
			"--models-dir", modelsDir, "--out", pyOut, "--sha256-out", pySHA, "--meta-out", pyMeta, "--source-commit", "abc1234")

		goOut := filepath.Join(tmp, "go", "catalog.bundle.json")
		goSHA := filepath.Join(tmp, "go", "catalog.bundle.json.sha256")
		goMeta := filepath.Join(tmp, "go", "catalog-meta.json")
		res, err := BuildCatalogBundle(modelsDir, BuildBundleOptions{
			OutPath: goOut, SHA256Out: goSHA, MetaOut: goMeta, SourceCommit: "abc1234",
		})
		if err != nil {
			t.Fatalf("BuildCatalogBundle: %v", err)
		}
		pyRaw, _ := os.ReadFile(pyOut)
		goRaw, _ := os.ReadFile(goOut)
		if !bytes.Equal(goRaw, pyRaw) {
			t.Fatalf("bundle bytes differ: go=%d bytes (sha=%s), py=%d bytes (sha=%s)",
				len(goRaw), sha256Hex(goRaw), len(pyRaw), sha256Hex(pyRaw))
		}
		pySHABytes, _ := os.ReadFile(pySHA)
		goSHABytes, _ := os.ReadFile(goSHA)
		if string(goSHABytes) != string(pySHABytes) {
			t.Fatalf(".sha256 mismatch:\n got=%q\nwant=%q", string(goSHABytes), string(pySHABytes))
		}
		var pyMetaDoc, goMetaDoc BuildBundleMeta
		if err := json.Unmarshal(mustReadFile(t, pyMeta), &pyMetaDoc); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(mustReadFile(t, goMeta), &goMetaDoc); err != nil {
			t.Fatal(err)
		}
		pyMetaDoc.GeneratedAt, goMetaDoc.GeneratedAt = "", ""
		if !reflect.DeepEqual(goMetaDoc, pyMetaDoc) || res.Meta.SHA256 != pyMetaDoc.SHA256 {
			t.Fatalf("meta mismatch:\n got=%+v\nwant=%+v", goMetaDoc, pyMetaDoc)
		}
	})
}

func TestValidateCatalogRawNegativeCases(t *testing.T) {
	modelsDir := FindRepoModelsDir()
	if modelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	baseBytes := mustReadFile(t, filepath.Join(modelsDir, "catalog.json"))
	cloneCatalog := func(t *testing.T) map[string]any {
		t.Helper()
		doc, err := decodeRawJSONObject(baseBytes, "catalog.json")
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	findFirstHFArtifact := func(doc map[string]any) map[string]any {
		for _, fam := range mapSlice(doc["models"]) {
			for _, art := range mapSlice(fam["artifacts"]) {
				if hf := asMap(asMap(art["sources"])["hf"]); len(hf) > 0 {
					return art
				}
			}
		}
		t.Fatal("no hf artifact found in catalog")
		return nil
	}

	t.Run("derived fields stripped cleanly", func(t *testing.T) {
		doc := cloneCatalog(t)
		doc["_source_kind"] = "bundled"
		fam := doc["models"].([]any)[0].(map[string]any)
		fam["curation_tier"] = "verified"
		art := fam["artifacts"].([]any)[0].(map[string]any)
		art["curation_tier"] = "verified"
		art["evidence"] = []any{}
		if errs := ValidateCatalogRaw(doc, nil); len(errs) != 0 {
			t.Fatalf("expected derived fields to strip cleanly, got %v", errs)
		}
	})

	t.Run("bad revision rejected", func(t *testing.T) {
		doc := cloneCatalog(t)
		art := findFirstHFArtifact(doc)
		art["sources"].(map[string]any)["hf"].(map[string]any)["revision"] = "main"
		errs := ValidateCatalogRaw(doc, nil)
		assertContainsError(t, errs, "revision must be 40-char lowercase hex")
	})

	t.Run("untrusted host rejected", func(t *testing.T) {
		doc := cloneCatalog(t)
		art := findFirstHFArtifact(doc)
		art["sources"].(map[string]any)["hf"].(map[string]any)["repo"] = "https://evil.example/org/model"
		errs := ValidateCatalogRaw(doc, nil)
		assertContainsError(t, errs, "untrusted host")
	})

	t.Run("duplicate family id rejected", func(t *testing.T) {
		doc := cloneCatalog(t)
		models := doc["models"].([]any)
		dup := mustCloneMap(t, models[0].(map[string]any))
		dup["artifacts"].([]any)[0].(map[string]any)["id"] = "unique-art-for-dup-fam"
		doc["models"] = append(models, dup)
		errs := ValidateCatalogRaw(doc, nil)
		assertContainsError(t, errs, "duplicate family id:")
	})

	t.Run("duplicate artifact id rejected", func(t *testing.T) {
		doc := cloneCatalog(t)
		fam := doc["models"].([]any)[0].(map[string]any)
		arts := fam["artifacts"].([]any)
		fam["artifacts"] = append(arts, mustCloneMap(t, arts[0].(map[string]any)))
		errs := ValidateCatalogRaw(doc, nil)
		assertContainsError(t, errs, "duplicate artifact id:")
	})

	t.Run("bad evidence schema and stale inferyard_version rejected", func(t *testing.T) {
		doc := cloneCatalog(t)
		artID := doc["models"].([]any)[0].(map[string]any)["artifacts"].([]any)[0].(map[string]any)["id"].(string)
		badEv := map[string]map[string]any{
			artID: {
				"schema_version": 1,
				"definition":     "model-evidence.v1",
				"artifact_id":    artID,
				"entries": []any{
					map[string]any{
						"engine": "invalid-engine", "backends": []any{"cuda"},
						"suite": "zh-core", "bundle_version": "3.1.0", "scorer_version": "phase2.v3",
						"passed": 10, "total": 10, "pass_rate": 1.5,
						"speed_tps": 10.0, "speed_metric": "decode_tps",
						"peak_mem_bytes": 1024, "hardware_label": "GPU",
						"inferyard_version": "0.0.44",
					},
				},
			},
			"unknown-artifact-id": {
				"schema_version": 1, "definition": "model-evidence.v1",
				"artifact_id": "unknown-artifact-id", "entries": []any{},
			},
		}
		errs := ValidateCatalogRaw(doc, badEv)
		assertContainsError(t, errs, "evidence references unknown artifact_id: unknown-artifact-id")
		assertContainsError(t, errs, "legacy inferyard_version field not allowed")
		assertContainsError(t, errs, "schema error")
	})

	t.Run("BuildCatalogBundle refuses invalid models dir", func(t *testing.T) {
		badDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(badDir, "catalog.json"), []byte(`{"schema_version":1,"definition":"model-catalog.v1","models":[]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := BuildCatalogBundle(badDir, BuildBundleOptions{}); err == nil {
			t.Fatal("expected BuildCatalogBundle to reject empty models catalog")
		}
	})
}

func assertContainsError(t *testing.T, errs []string, substr string) {
	t.Helper()
	for _, e := range errs {
		if strings.Contains(e, substr) {
			return
		}
	}
	t.Fatalf("expected error containing %q, got %v", substr, errs)
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustCloneMap(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	doc, err := decodeRawJSONObject(mustMarshal(t, m), "clone")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}
