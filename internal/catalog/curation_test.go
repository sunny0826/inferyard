package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"inferyard/internal/contracts/schemas"
	"inferyard/internal/evidence"
)

const pyPlanMatrixParityDriver = `
import json, sys
from pathlib import Path
from inferyard.catalog.curation import MatrixPlanOptions, plan_pending_matrix
from inferyard.catalog.loader import load_catalog

req = json.loads(sys.stdin.read())
cat = load_catalog(models_dir=Path(req["models_dir"]), use_cache=False)
out = {}
for case in req["cases"]:
    opts_raw = case.get("options") or {}
    opts = MatrixPlanOptions(
        suite=opts_raw.get("suite") or "zh-core",
        smoke_suite=opts_raw.get("smoke_suite") or "zh-smoke",
        smoke_min_pass_rate=opts_raw.get("smoke_min_pass_rate", 0.6),
        reasoning_mode=opts_raw.get("reasoning_mode") or "on",
        run_id=opts_raw.get("run_id"),
        expected_version=opts_raw.get("expected_version"),
        disk_budget_bytes=opts_raw.get("disk_budget_bytes"),
        max_models=opts_raw.get("max_models", 8),
    )
    out[case["name"]] = plan_pending_matrix(
        cat,
        hardware=case["hardware"],
        node_name=case["node"],
        assets_scan=case.get("assets_scan"),
        options=opts,
    )
sys.stdout.write(json.dumps(out))
`

func TestPlanMatrixCrossLanguageParity(t *testing.T) {
	modelsDir := FindRepoModelsDir()
	if modelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(modelsDir)
	cat, evMap, err := LoadFromDir(modelsDir)
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	planSchema, err := schemas.Compile("matrix_plan")
	if err != nil {
		t.Fatalf("compile matrix_plan schema: %v", err)
	}

	var qwen4b RawArtifact
	for _, fam := range cat.Models {
		for _, art := range fam.Artifacts {
			if art.ID == "model-qwen3-4b-q4km" {
				qwen4b = art
			}
		}
	}
	if qwen4b.ID == "" || qwen4b.Sources.HF == nil {
		t.Skip("model-qwen3-4b-q4km not found in repo catalog")
	}
	qwenName := filepath.Base(qwen4b.Sources.HF.Path)
	qwenLocal := "C:/models/" + qwenName

	winRTX := map[string]any{
		"platform": "Windows", "os_version": "11",
		"memory":  map[string]any{"total_bytes": 64 * GiB, "available_bytes": 50 * GiB},
		"storage": map[string]any{"models_disk_free_bytes": 500 * GiB},
		"gpu": map[string]any{"devices": []any{
			map[string]any{"vendor": "nvidia", "name": "NVIDIA GeForce RTX 5090", "memory_total_bytes": 32 * GiB, "compute_capability": "12.0"},
		}},
	}
	mac64 := map[string]any{
		"platform": "Darwin", "os_version": "15.4",
		"memory":  map[string]any{"total_bytes": 64 * GiB, "available_bytes": 52 * GiB},
		"storage": map[string]any{"models_disk_free_bytes": 400 * GiB},
		"gpu":     map[string]any{"devices": []any{map[string]any{"vendor": "apple", "name": "Apple M4 Max", "metal_supported": true}}},
	}
	zeroDisk := map[string]any{
		"platform": "Windows", "memory_total_bytes": 64 * GiB, "models_disk_free_bytes": 10 * GiB, "disk_free_bytes": 200 * GiB,
		"gpu": map[string]any{"devices": []any{map[string]any{"vendor": "nvidia", "name": "RTX 5090", "memory_total_bytes": 32 * GiB}}},
	}

	budget40G := int64(40 * GiB)
	cases := []struct {
		name       string
		hw         map[string]any
		node       string
		assetsScan map[string]any
		opts       MatrixPlanOptions
	}{
		{
			name: "win_rtx_budget_40g",
			hw:   winRTX, node: "win-rtx5090",
			opts: MatrixPlanOptions{
				RunID: "parity-win-01", ExpectedVersion: "0.0.49",
				DiskBudgetBytes: &budget40G, MaxModels: 4,
			},
		},
		{
			name: "mac_64g_reasoning_off",
			hw:   mac64, node: "mac-m4-max",
			opts: MatrixPlanOptions{
				RunID: "parity-mac-01", ExpectedVersion: "0.0.49",
				ReasoningMode: "off", MaxModels: 6,
			},
		},
		{
			name: "smoke_suite_with_assets_scan_and_engine",
			hw:   winRTX, node: "win-5090",
			assetsScan: map[string]any{
				"models": []any{
					map[string]any{"path": qwenLocal, "name": qwenName, "available": false, "size_bytes": qwen4b.DownloadBytes},
					map[string]any{"path": "C:/models/unknown/" + qwenName, "name": qwenName, "available": true, "size_bytes": nil},
					map[string]any{"path": qwenLocal, "name": qwenName, "available": true, "size_bytes": qwen4b.DownloadBytes},
				},
				"engines": []any{
					map[string]any{"name": "llama-server", "path": "C:/engines/llama-server.exe", "family": "llama-cpp"},
				},
			},
			opts: MatrixPlanOptions{
				Suite: "zh-smoke", RunID: "parity-smoke-01", ExpectedVersion: "0.0.49", MaxModels: 30,
			},
		},
		{
			name: "zero_remaining_disk_budget",
			hw:   zeroDisk, node: "tight-node",
			opts: MatrixPlanOptions{RunID: "parity-zero-01", ExpectedVersion: "0.0.49"},
		},
	}

	pyCases := make([]map[string]any, len(cases))
	for i, tc := range cases {
		optsMap := map[string]any{
			"suite":            tc.opts.Suite,
			"reasoning_mode":   tc.opts.ReasoningMode,
			"run_id":           tc.opts.RunID,
			"expected_version": tc.opts.ExpectedVersion,
		}
		if tc.opts.DiskBudgetBytes != nil {
			optsMap["disk_budget_bytes"] = *tc.opts.DiskBudgetBytes
		}
		if tc.opts.MaxModels > 0 {
			optsMap["max_models"] = tc.opts.MaxModels
		}
		pyCases[i] = map[string]any{
			"name": tc.name, "hardware": tc.hw, "node": tc.node,
			"assets_scan": tc.assetsScan, "options": optsMap,
		}
	}
	pyInput, _ := json.Marshal(map[string]any{"models_dir": modelsDir, "cases": pyCases})
	pyRaw := runPythonCLI(t, repoRoot, pyInput, "-c", pyPlanMatrixParityDriver)
	var pyResults map[string]MatrixPlanBundle
	if err := json.Unmarshal(pyRaw, &pyResults); err != nil {
		t.Fatalf("decode python plan_pending_matrix: %v", err)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PlanPendingMatrix(cat, evMap, tc.hw, tc.node, tc.assetsScan, tc.opts)
			want, ok := pyResults[tc.name]
			if !ok {
				t.Fatalf("missing python result for %s", tc.name)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("[%s] PlanPendingMatrix mismatch:\n got=%+v\nwant=%+v", tc.name, got, want)
			}
			if len(got.MatrixPlan.Groups) > 0 {
				norm, err := normalizeJSONValue(got.MatrixPlan)
				if err != nil {
					t.Fatalf("normalize matrix_plan: %v", err)
				}
				if err := planSchema.Validate(norm); err != nil {
					t.Fatalf("[%s] matrix_plan schema validation failed: %v", tc.name, err)
				}
			}
		})
	}
}

func TestPlanMatrixCommandWritesOnlyWhenNonEmptyAndValidatesHW(t *testing.T) {
	modelsDir := FindRepoModelsDir()
	if modelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	tmp := t.TempDir()
	fixedNow := func() time.Time { return time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC) }

	// 1. Tiny hardware yields empty groups -> status="empty" and does NOT write --out.
	tinyHW := filepath.Join(tmp, "tiny-hw.json")
	writeTestJSON(t, tinyHW, map[string]any{
		"platform": "Windows", "memory_total_bytes": 128 * (1 << 20), "disk_free_bytes": 1 << 20,
		"gpu": map[string]any{"devices": []any{}},
	})
	emptyOut := filepath.Join(tmp, "empty-plan.json")
	bundle, status, err := PlanPendingMatrixCommand(PlanMatrixCommandOptions{
		ModelsDir: modelsDir, HardwareJSON: tinyHW, OutPath: emptyOut, Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("PlanPendingMatrixCommand(tiny): %v", err)
	}
	if status != "empty" || len(bundle.MatrixPlan.Groups) != 0 || bundle.WrittenPlanPath != "" {
		t.Fatalf("expected empty status and no written path, got status=%q groups=%d written=%q", status, len(bundle.MatrixPlan.Groups), bundle.WrittenPlanPath)
	}
	if _, statErr := os.Stat(emptyOut); !os.IsNotExist(statErr) {
		t.Fatalf("expected empty plan file NOT to be written, stat=%v", statErr)
	}

	// 2. Capable hardware writes schema-valid matrix_plan atomically and unwraps assets envelope.
	bigHW := filepath.Join(tmp, "big-hw.json")
	writeTestJSON(t, bigHW, map[string]any{
		"details": map[string]any{"hardware": map[string]any{
			"platform": "Linux", "memory_total_bytes": 64 * GiB, "disk_free_bytes": 500 * GiB,
			"gpu": map[string]any{"devices": []any{
				map[string]any{"vendor": "nvidia", "name": "RTX 4090", "memory_total_bytes": 24 * GiB, "compute_capability": "8.9"},
			}},
		}},
	})
	assetsPath := filepath.Join(tmp, "assets.json")
	writeTestJSON(t, assetsPath, map[string]any{
		"details": map[string]any{
			"models":  []any{},
			"engines": []any{map[string]any{"name": "llama-server", "path": "/usr/local/bin/llama-server", "family": "llama-cpp"}},
		},
	})
	planOut := filepath.Join(tmp, "nested", "matrix-plan.json")
	bundle, status, err = PlanPendingMatrixCommand(PlanMatrixCommandOptions{
		ModelsDir: modelsDir, HardwareJSON: bigHW, AssetsJSON: assetsPath, OutPath: planOut, Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("PlanPendingMatrixCommand(big): %v", err)
	}
	if status != "planned" || bundle.WrittenPlanPath != planOut || bundle.MatrixPlan.Node != "Linux" {
		t.Fatalf("unexpected planned result: status=%q written=%q node=%q", status, bundle.WrittenPlanPath, bundle.MatrixPlan.Node)
	}
	if bundle.MatrixPlan.RunID != "catalog-pending-20261210-0830" {
		t.Fatalf("unexpected default run_id: %q", bundle.MatrixPlan.RunID)
	}
	if _, err := os.Stat(planOut); err != nil {
		t.Fatalf("expected written plan file at %s: %v", planOut, err)
	}

	// 3. Invalid hardware JSON (array instead of object) returns ContractError("hardware_json").
	badHW := filepath.Join(tmp, "bad-hw.json")
	if err := os.WriteFile(badHW, []byte(`[1, 2, 3]`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err = PlanPendingMatrixCommand(PlanMatrixCommandOptions{ModelsDir: modelsDir, HardwareJSON: badHW})
	var ce *evidence.ContractError
	if !errors.As(err, &ce) || ce.Field != "hardware_json" {
		t.Fatalf("expected ContractError(hardware_json), got %v", err)
	}
}
