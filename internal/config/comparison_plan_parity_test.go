package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestComparisonPlanWriteReadAndValidate(t *testing.T) {
	fix := buildComparisonFixture(t)
	goOut := filepath.Join(fix.root, "go-plan-1")
	goOut2 := filepath.Join(fix.root, "go-plan-2")

	opts := ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore, fix.leftSecond},
		RightConfigs: []string{fix.rightCore, fix.rightSecond},
		Bundles:      []string{fix.bundleA, fix.bundleB},
		ExperimentID: "contract-compare-v1",
		Destination:  goOut,
	}
	goPlan, err := WriteComparisonPlan(opts)
	if err != nil {
		t.Fatalf("WriteComparisonPlan: %v", err)
	}
	opts2 := opts
	opts2.Destination = goOut2
	goPlan2, err := WriteComparisonPlan(opts2)
	if err != nil {
		t.Fatalf("WriteComparisonPlan(2): %v", err)
	}
	if goPlan["plan_sha256"] == "" || goPlan2["plan_sha256"] == "" {
		t.Fatalf("expected non-empty plan_sha256: %v / %v", goPlan["plan_sha256"], goPlan2["plan_sha256"])
	}

	// Verify experiment.json and all frozen side configs & bundles exist and are byte-identical across destinations.
	for _, rel := range []string{
		"experiment.json",
		"a-core-config.json",
		"b-core-config.json",
		"a-pelican-config.json",
		"b-pelican-config.json",
		"bundle-core.json",
		"bundle-pelican.json",
	} {
		raw1, err := os.ReadFile(filepath.Join(goOut, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		raw2, err := os.ReadFile(filepath.Join(goOut2, rel))
		if err != nil {
			t.Fatalf("read2 %s: %v", rel, err)
		}
		if !bytes.Equal(raw1, raw2) {
			t.Fatalf("artifact %s not deterministic", rel)
		}
	}

	fp, err := ReadFrozenPlan(filepath.Join(goOut, "plan.json"))
	if err != nil {
		t.Fatalf("ReadFrozenPlan: %v", err)
	}
	if fp.Plan["plan_sha256"] != goPlan["plan_sha256"] {
		t.Fatalf("frozen plan_sha256 mismatch: %v vs %v", fp.Plan["plan_sha256"], goPlan["plan_sha256"])
	}
	slots, err := ValidateComparisonPlan(fp.Plan, fp.Workloads)
	if err != nil || len(slots) != 12 {
		t.Fatalf("ValidateComparisonPlan: slots=%d err=%v", len(slots), err)
	}
}

func TestComparisonPlanErrorContracts(t *testing.T) {
	fix := buildComparisonFixture(t)
	existingDir := filepath.Join(fix.root, "already-there")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		opts       ComparisonPlanOptions
		wantField  string
		wantReason string
	}{
		{
			name: "missing_coverage",
			opts: ComparisonPlanOptions{
				LeftConfigs:  []string{fix.leftCore},
				RightConfigs: []string{fix.rightCore, fix.rightSecond},
				Bundles:      []string{fix.bundleA, fix.bundleB},
			},
			wantField:  "compare_plan.bundle",
			wantReason: "left configs do not cover the declared bundles",
		},
		{
			name: "same_family",
			opts: ComparisonPlanOptions{
				LeftConfigs:  []string{fix.leftCore},
				RightConfigs: []string{fix.leftCore},
				Bundles:      []string{fix.bundleA},
			},
			wantField:  "compare_plan.engines",
			wantReason: "engine_family_did_not_change",
		},
		{
			name: "existing_out_dir",
			opts: ComparisonPlanOptions{
				LeftConfigs:  []string{fix.leftCore},
				RightConfigs: []string{fix.rightCore},
				Bundles:      []string{fix.bundleA},
				Destination:  existingDir,
			},
			wantField:  "compare_plan.out",
			wantReason: "output directory must not exist",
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
			wantField:  "compare_plan.experiment_id",
			wantReason: "invalid experiment id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, goErr := FreezeComparisonPlan(tc.opts)
			assertContractErr(t, goErr, tc.wantField, tc.wantReason)
		})
	}
}
