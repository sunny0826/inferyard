package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"inferyard/internal/evidence"
)

const pyImportEvidenceParityDriver = `
import json, sys
from pathlib import Path
from inferyard.catalog.evidence_import import import_evidence

req = json.loads(sys.stdin.read())
res = import_evidence(
    Path(req["report"]),
    models_dir=Path(req["models_dir"]),
    artifact_id=req.get("artifact_id") or None,
)
sys.stdout.write(json.dumps(res))
`

func copyRepoCatalogToTemp(t *testing.T, repoModelsDir, dstDir string) string {
	t.Helper()
	modelsDir := filepath.Join(dstDir, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(repoModelsDir, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "catalog.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return modelsDir
}

func stripMeasuredAtFromEvidence(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read evidence %s: %v", path, err)
	}
	doc, err := decodeJSONObjectUseNumber(raw)
	if err != nil {
		t.Fatalf("decode evidence %s: %v", path, err)
	}
	for _, entry := range mapSlice(doc["entries"]) {
		if asString(entry["measured_at"]) == "" {
			t.Fatalf("expected non-empty measured_at in %s", path)
		}
		delete(entry, "measured_at")
	}
	return doc
}

func TestImportEvidenceMatrixSummaryAndCompanionParity(t *testing.T) {
	repoModelsDir := FindRepoModelsDir()
	if repoModelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(repoModelsDir)
	tmp := t.TempDir()

	// Cross-machine matrix-summary with Windows remote paths + sibling report/studio.json + matrix-plan.json.
	nodeDir := filepath.Join(tmp, "win-node")
	if err := os.MkdirAll(filepath.Join(nodeDir, "report"), 0o755); err != nil {
		t.Fatal(err)
	}
	remoteOK := `D:\inferyard\run1\runs\trial-ok`
	remoteSlow := `D:\inferyard\run1\runs\trial-slow`
	writeTestJSON(t, filepath.Join(nodeDir, "matrix-plan.json"), map[string]any{"reasoning_mode": "on"})
	writeTestJSON(t, filepath.Join(nodeDir, "report", "studio.json"), map[string]any{
		"runs": []any{
			map[string]any{
				"source":  map[string]any{"path": remoteOK},
				"profile": map[string]any{"engine": map[string]any{"family": "llama-cpp", "backend": "cuda"}},
				"facets":  map[string]any{"bundle_label": "zh-core · 3.1.0"},
			},
			map[string]any{
				"source":  map[string]any{"path": remoteSlow},
				"profile": map[string]any{"engine": map[string]any{"family": "llama-cpp", "backend": "cuda"}},
				"facets":  map[string]any{"bundle_label": "zh-core · 3.1.0"},
			},
		},
	})

	// Local trial dir with inputs.json (layout_version 2) + events.jsonl scorer_version fallback.
	localRun := filepath.Join(nodeDir, "trials", "t-local")
	if err := os.MkdirAll(localRun, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestJSON(t, filepath.Join(localRun, "inputs.json"), map[string]any{
		"layout_version": 2,
		"documents": map[string]any{
			"config": map[string]any{"payload": map[string]any{
				"engine":     map[string]any{"adapter": "prism_llama_server_v1", "backend": "rocm"},
				"generation": map[string]any{"reasoning_mode": "off"},
			}},
			"bundle": map[string]any{"payload": map[string]any{"bundle_id": "zh-core-v3", "version": "3.1.0"}},
		},
	})
	if err := os.WriteFile(
		filepath.Join(localRun, "events.jsonl"),
		[]byte(`{"event_type":"request_scored","data":{"scorer_version":"phase2.v3"}}`+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	summaryPath := filepath.Join(nodeDir, "matrix-summary.json")
	writeTestJSON(t, summaryPath, map[string]any{
		"run_id":        "cross-machine-01",
		"node":          "Win RTX 5090",
		"suite":         "zh-core",
		"studio_report": `D:\inferyard\run1\report\studio.json`,
		"trials": []any{
			map[string]any{
				"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "status": "done",
				"passed": 96, "total": 120, "decode_tps": 88.456, "peak_rss_bytes": 4 * GiB,
				"below_speed_floor": false, "run_path": remoteOK,
			},
			map[string]any{
				"model": "model-smollm2-135m", "engine": "llama.cpp", "status": "done",
				"passed": 55, "total": 120, "decode_tokens_per_second": 210.2, "peak_mem_bytes": 512 * (1 << 20),
				"run_path": localRun,
			},
			map[string]any{
				"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "status": "done",
				"passed": 80, "total": 120, "decode_tps": 5.0, "below_speed_floor": true, "run_path": remoteSlow,
			},
			map[string]any{
				"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "status": "done",
				"passed": nil, "total": 120, "decode_tps": 50.0, "backend": "cuda",
			},
			map[string]any{
				"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "status": "done",
				"passed": 80, "total": 120, "decode_tps": 55.0,
			},
			map[string]any{
				"model": "model-nonexistent-999b", "engine_family": "llama-cpp", "backend": "cuda", "status": "done",
				"passed": 80, "total": 120, "decode_tps": 55.0,
			},
		},
	})

	goModels := copyRepoCatalogToTemp(t, repoModelsDir, filepath.Join(tmp, "go"))
	pyModels := copyRepoCatalogToTemp(t, repoModelsDir, filepath.Join(tmp, "py"))

	fixedNow := func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) }
	goRes, err := ImportEvidence(summaryPath, ImportEvidenceOptions{ModelsDir: goModels, Now: fixedNow})
	if err != nil {
		t.Fatalf("Go ImportEvidence: %v", err)
	}

	pyReq, _ := json.Marshal(map[string]any{"report": summaryPath, "models_dir": pyModels})
	pyOut := runPythonCLI(t, repoRoot, pyReq, "-c", pyImportEvidenceParityDriver)
	var pyRes ImportEvidenceResult
	if err := json.Unmarshal(pyOut, &pyRes); err != nil {
		t.Fatalf("decode python import_evidence: %v", err)
	}

	if !reflect.DeepEqual(goRes.Imported, pyRes.Imported) {
		t.Fatalf("imported mismatch:\n got=%v\nwant=%v", goRes.Imported, pyRes.Imported)
	}
	if !reflect.DeepEqual(goRes.Rejected, pyRes.Rejected) {
		t.Fatalf("rejected mismatch:\n got=%+v\nwant=%+v", goRes.Rejected, pyRes.Rejected)
	}
	for _, aid := range goRes.Imported {
		goDoc := stripMeasuredAtFromEvidence(t, filepath.Join(goModels, "evidence", aid+".json"))
		pyDoc := stripMeasuredAtFromEvidence(t, filepath.Join(pyModels, "evidence", aid+".json"))
		if !reflect.DeepEqual(goDoc, pyDoc) {
			t.Fatalf("evidence doc mismatch for %s:\n got=%#v\nwant=%#v", aid, goDoc, pyDoc)
		}
	}

	ver, err := VerifyModelsDir(goModels)
	if err != nil || len(ver.Errors) != 0 {
		t.Fatalf("VerifyModelsDir after Go import failed: err=%v errors=%v", err, ver.Errors)
	}

	// Upsert same (engine, backends, suite) replaces in-place; different backend appends.
	writeTestJSON(t, summaryPath, map[string]any{
		"run_id": "cross-machine-02", "node": "Mac Studio", "suite": "zh-core",
		"trials": []any{
			map[string]any{
				"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "backend": "cuda",
				"status": "done", "passed": 100, "total": 120, "decode_tps": 99.5,
			},
			map[string]any{
				"model": "model-qwen3-4b-q4km", "engine_family": "llama-cpp", "backend": "metal",
				"status": "done", "passed": 98, "total": 120, "decode_tps": 72.0,
			},
		},
	})
	if _, err := ImportEvidence(summaryPath, ImportEvidenceOptions{ModelsDir: goModels, Now: fixedNow}); err != nil {
		t.Fatalf("second ImportEvidence: %v", err)
	}
	updatedDoc := stripMeasuredAtFromEvidence(t, filepath.Join(goModels, "evidence", "model-qwen3-4b-q4km.json"))
	entries := mapSlice(updatedDoc["entries"])
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries after upsert+append, got %d", len(entries))
	}
	if p := optInt64(entries[0]["passed"]); p == nil || *p != 100 {
		t.Fatalf("expected updated cuda entry passed=100, got %v", entries[0]["passed"])
	}
}

func TestImportEvidenceStudioReportAndErrorsParity(t *testing.T) {
	repoModelsDir := FindRepoModelsDir()
	if repoModelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(repoModelsDir)
	tmp := t.TempDir()

	studioReport := filepath.Join(tmp, "studio.json")
	writeTestJSON(t, studioReport, map[string]any{
		"kind": "studio-report.v1",
		"runs": []any{
			map[string]any{
				"source": map[string]any{"run_id": "run-studio-01", "path": filepath.Join(tmp, "trials", "t1")},
				"model":  "Qwen3-4B-Q4_K_M.gguf",
				"facets": map[string]any{"bundle_label": "zh-core-v3 · 3.0.0"},
				"profile": map[string]any{
					"title":   "AMD ROCm Node",
					"engine":  map[string]any{"adapter": "llama_cpp_b11146_v1", "backend": "hip"},
					"machine": map[string]any{"cpu": "AMD Ryzen 9"},
				},
				"dashboard": map[string]any{
					"quality":                map[string]any{"numerator": 96, "denominator": 120, "excluded": 0, "complete": true},
					"throughput":             map[string]any{"output_tokens_per_second": 112.4, "decode_tokens_per_second": 128.6},
					"sampled_peak_rss_bytes": 4 * GiB,
				},
			},
		},
	})

	goModels := copyRepoCatalogToTemp(t, repoModelsDir, filepath.Join(tmp, "go"))
	pyModels := copyRepoCatalogToTemp(t, repoModelsDir, filepath.Join(tmp, "py"))

	goRes, err := ImportEvidence(studioReport, ImportEvidenceOptions{
		ModelsDir:  goModels,
		ArtifactID: "model-qwen3-4b-q4km",
	})
	if err != nil {
		t.Fatalf("Go ImportEvidence studio: %v", err)
	}
	pyReq, _ := json.Marshal(map[string]any{
		"report": studioReport, "models_dir": pyModels, "artifact_id": "model-qwen3-4b-q4km",
	})
	pyOut := runPythonCLI(t, repoRoot, pyReq, "-c", pyImportEvidenceParityDriver)
	var pyRes ImportEvidenceResult
	if err := json.Unmarshal(pyOut, &pyRes); err != nil {
		t.Fatalf("decode python studio import: %v", err)
	}
	if !reflect.DeepEqual(goRes.Imported, pyRes.Imported) || !reflect.DeepEqual(goRes.Rejected, pyRes.Rejected) {
		t.Fatalf("studio import mismatch:\n got=%+v\nwant=%+v", goRes, pyRes)
	}
	goDoc := stripMeasuredAtFromEvidence(t, filepath.Join(goModels, "evidence", "model-qwen3-4b-q4km.json"))
	pyDoc := stripMeasuredAtFromEvidence(t, filepath.Join(pyModels, "evidence", "model-qwen3-4b-q4km.json"))
	if !reflect.DeepEqual(goDoc, pyDoc) {
		t.Fatalf("studio evidence mismatch:\n got=%#v\nwant=%#v", goDoc, pyDoc)
	}

	// Missing reportPath returns ContractError("report", ...).
	_, err = ImportEvidence("", ImportEvidenceOptions{ModelsDir: goModels})
	var ce *evidence.ContractError
	if !errors.As(err, &ce) || ce.Field != "report" || !strings.Contains(ce.Reason, "--report") {
		t.Fatalf("expected ContractError(report), got %v", err)
	}

	// Unrecognized report format returns rejected without crashing.
	badReport := filepath.Join(tmp, "unknown.json")
	writeTestJSON(t, badReport, map[string]any{"hello": "world"})
	badRes, err := ImportEvidence(badReport, ImportEvidenceOptions{ModelsDir: goModels})
	if err != nil {
		t.Fatalf("ImportEvidence unknown format: %v", err)
	}
	if len(badRes.Imported) != 0 || len(badRes.Rejected) != 1 || badRes.Rejected[0].Reason != "unrecognized_report_format" {
		t.Fatalf("unexpected unrecognized format result: %+v", badRes)
	}
}

func writeTestJSON(t *testing.T, dst string, val any) {
	t.Helper()
	raw, err := marshalIndentedJSON(val)
	if err != nil {
		t.Fatalf("marshal %s: %v", dst, err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}
