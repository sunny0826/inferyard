package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

const pyComparePlanParityDriver = `
import json, sys
from pathlib import Path
from inferyard.config.comparison_plan import freeze, validate_comparison_plan
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError

req = json.loads(sys.stdin.read())
mode = req["mode"]
if mode == "freeze":
    dest = Path(req["dest"]) if req.get("dest") else None
    plan = freeze(
        tuple(Path(p) for p in req["left"]),
        tuple(Path(p) for p in req["right"]),
        tuple(req.get("bundles") or ()),
        experiment_id=req.get("experiment_id"),
        destination=dest,
    )
    sys.stdout.buffer.write(json_bytes(plan))
elif mode == "verify_go_plan":
    plan, loaded = read_frozen_plan(Path(req["plan_json"]))
    slots = validate_comparison_plan(plan, loaded)
    out = {"plan_sha256": plan["plan_sha256"], "slot_count": len(slots), "workloads": [s.workload_id for s in slots]}
    sys.stdout.write(json.dumps(out))
elif mode == "error":
    try:
        freeze(
            tuple(Path(p) for p in req["left"]),
            tuple(Path(p) for p in req["right"]),
            tuple(req.get("bundles") or ()),
            experiment_id=req.get("experiment_id"),
            destination=Path(req["dest"]) if req.get("dest") else None,
        )
    except ContractError as exc:
        sys.stdout.write(json.dumps({"field": exc.path, "reason": exc.reason}))
    else:
        raise AssertionError("expected ContractError")
`

func TestComparisonPlanCrossLanguageParity(t *testing.T) {
	fix := buildComparisonFixture(t)
	goOut := filepath.Join(fix.root, "go-plan")
	pyOut := filepath.Join(fix.root, "py-plan")

	goPlan, err := WriteComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore, fix.leftSecond},
		RightConfigs: []string{fix.rightCore, fix.rightSecond},
		Bundles:      []string{fix.bundleA, fix.bundleB},
		ExperimentID: "parity-compare-v1",
		Destination:  goOut,
	})
	if err != nil {
		t.Fatalf("Go WriteComparisonPlan: %v", err)
	}

	reqBytes, _ := json.Marshal(map[string]any{
		"mode":          "freeze",
		"left":          []string{fix.leftCore, fix.leftSecond},
		"right":         []string{fix.rightCore, fix.rightSecond},
		"bundles":       []string{fix.bundleA, fix.bundleB},
		"experiment_id": "parity-compare-v1",
		"dest":          pyOut,
	})
	pyBytes := runPython(t, pyComparePlanParityDriver, reqBytes)
	pyPlan, err := ParseJSONObject(pyBytes, "plan")
	if err != nil {
		t.Fatalf("parse python plan: %v", err)
	}

	// Verify experiment.json and all frozen side configs & bundles match byte-for-byte.
	for _, rel := range []string{
		"experiment.json",
		"a-core-config.json",
		"b-core-config.json",
		"a-pelican-config.json",
		"b-pelican-config.json",
		"bundle-core.json",
		"bundle-pelican.json",
	} {
		goRaw, err := os.ReadFile(filepath.Join(goOut, rel))
		if err != nil {
			t.Fatalf("read go %s: %v", rel, err)
		}
		pyRaw, err := os.ReadFile(filepath.Join(pyOut, rel))
		if err != nil {
			t.Fatalf("read py %s: %v", rel, err)
		}
		if !bytes.Equal(goRaw, pyRaw) {
			t.Fatalf("artifact %s byte mismatch:\n--- GO ---\n%s\n--- PY ---\n%s", rel, string(goRaw), string(pyRaw))
		}
	}

	// Verify trials, totals, limitations, and runtime-config hashes match byte-for-byte.
	for _, key := range []string{"schema_version", "experiment", "trials", "request_limit", "request_budget_seconds", "total_budget_seconds", "limitations"} {
		pyKeyBytes, err := canonicaljson.MarshalCompact(pyPlan[key])
		if err != nil {
			t.Fatalf("marshal py[%s]: %v", key, err)
		}
		assertJSONParity(t, "plan."+key, goPlan[key], pyKeyBytes)
	}

	// Cross-verify: Python read_frozen_plan + validate_comparison_plan accepts Go's written plan!
	verifyReq, _ := json.Marshal(map[string]any{
		"mode":      "verify_go_plan",
		"plan_json": filepath.Join(goOut, "plan.json"),
	})
	verifyOut := runPython(t, pyComparePlanParityDriver, verifyReq)
	var verifyRes struct {
		PlanSHA256 string   `json:"plan_sha256"`
		SlotCount  int      `json:"slot_count"`
		Workloads  []string `json:"workloads"`
	}
	if err := json.Unmarshal(verifyOut, &verifyRes); err != nil {
		t.Fatalf("decode verify_go_plan: %v", err)
	}
	if verifyRes.PlanSHA256 != goPlan["plan_sha256"] || verifyRes.SlotCount != 12 {
		t.Fatalf("python verification of go plan failed: %+v", verifyRes)
	}

	// Cross-verify: Go ReadFrozenPlan + ValidateComparisonPlan accepts Python's written plan!
	pyFP, err := ReadFrozenPlan(filepath.Join(pyOut, "plan.json"))
	if err != nil {
		t.Fatalf("Go ReadFrozenPlan on Python plan: %v", err)
	}
	slots, err := ValidateComparisonPlan(pyFP.Plan, pyFP.Workloads)
	if err != nil || len(slots) != 12 {
		t.Fatalf("Go ValidateComparisonPlan on Python plan: slots=%d err=%v", len(slots), err)
	}
}

func TestComparisonPlanErrorParity(t *testing.T) {
	fix := buildComparisonFixture(t)
	existingDir := filepath.Join(fix.root, "already-there")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		opts  ComparisonPlanOptions
		pyReq map[string]any
	}{
		{
			name: "missing_coverage",
			opts: ComparisonPlanOptions{
				LeftConfigs:  []string{fix.leftCore},
				RightConfigs: []string{fix.rightCore, fix.rightSecond},
				Bundles:      []string{fix.bundleA, fix.bundleB},
			},
			pyReq: map[string]any{
				"mode": "error", "left": []string{fix.leftCore},
				"right": []string{fix.rightCore, fix.rightSecond}, "bundles": []string{fix.bundleA, fix.bundleB},
			},
		},
		{
			name: "same_family",
			opts: ComparisonPlanOptions{
				LeftConfigs:  []string{fix.leftCore},
				RightConfigs: []string{fix.leftCore},
				Bundles:      []string{fix.bundleA},
			},
			pyReq: map[string]any{
				"mode": "error", "left": []string{fix.leftCore},
				"right": []string{fix.leftCore}, "bundles": []string{fix.bundleA},
			},
		},
		{
			name: "existing_out_dir",
			opts: ComparisonPlanOptions{
				LeftConfigs:  []string{fix.leftCore},
				RightConfigs: []string{fix.rightCore},
				Bundles:      []string{fix.bundleA},
				Destination:  existingDir,
			},
			pyReq: map[string]any{
				"mode": "error", "left": []string{fix.leftCore},
				"right": []string{fix.rightCore}, "bundles": []string{fix.bundleA}, "dest": existingDir,
			},
		},
		{
			name: "invalid_experiment_id",
			opts: ComparisonPlanOptions{
				LeftConfigs:     []string{fix.leftCore},
				RightConfigs:    []string{fix.rightCore},
				Bundles:         []string{fix.bundleA},
				ExperimentID:    "bad id!",
				HasExperimentID: true,
			},
			pyReq: map[string]any{
				"mode": "error", "left": []string{fix.leftCore},
				"right": []string{fix.rightCore}, "bundles": []string{fix.bundleA}, "experiment_id": "bad id!",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pyReqBytes, _ := json.Marshal(tc.pyReq)
			pyOut := runPython(t, pyComparePlanParityDriver, pyReqBytes)
			var pyErr struct {
				Field  string `json:"field"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(pyOut, &pyErr); err != nil {
				t.Fatalf("decode py error: %v", err)
			}
			_, goErr := FreezeComparisonPlan(tc.opts)
			assertContractErr(t, goErr, pyErr.Field, pyErr.Reason)
		})
	}
}
