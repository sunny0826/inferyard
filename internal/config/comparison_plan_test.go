package config

import (
	"path/filepath"
	"testing"
)

func TestComparisonPlanSlotHelpersAndPairBlockers(t *testing.T) {
	if ComparisonSlotSide(1) != "a" || ComparisonSlotSide(2) != "b" || ComparisonSlotSide(6) != "b" {
		t.Fatalf("unexpected slot sides")
	}
	if got := ComparisonSlotID(3, "a", "core"); got != "block-03-a-core" {
		t.Fatalf("slot id = %q", got)
	}
	for id, want := range map[string]string{
		"zh-core": "core", "zh-core-v3": "core", "zh-svg-pelican": "pelican", "custom-suite.v1": "custom-suite.v1",
	} {
		got, err := ComparisonBundleKey(map[string]any{"bundle_id": id})
		if err != nil || got != want {
			t.Fatalf("ComparisonBundleKey(%q) = (%q, %v), want %q", id, got, err, want)
		}
	}
	if _, err := ComparisonBundleKey(map[string]any{"bundle_id": "bad id with spaces"}); err == nil {
		t.Fatal("expected invalid bundle id error")
	}

	localCfg := func(family, kind, path string) map[string]any {
		return map[string]any{
			"definition": LocalConfigDefinition,
			"engine":     map[string]any{"family": family},
			"model":      map[string]any{"kind": kind, "local_path": path},
		}
	}
	if b := ConfigPairBlockers(localCfg("mlx-lm", "directory", "/m"), localCfg("omlx", "directory", "/m")); len(b) != 0 {
		t.Fatalf("expected no blockers for same-asset mlx-lm/omlx, got %v", b)
	}
	if b := ConfigPairBlockers(localCfg("mlx-lm", "directory", "/m1"), localCfg("omlx", "directory", "/m2")); len(b) != 1 || b[0] != "config.model.local_path:different" {
		t.Fatalf("expected local_path:different blocker, got %v", b)
	}
	if b := ConfigPairBlockers(localCfg("llama-cpp", "gguf", "/a.gguf"), localCfg("mlx-lm", "directory", "/m")); len(b) != 0 {
		t.Fatalf("expected no blockers for cross-format llama-cpp/mlx-lm, got %v", b)
	}
	if b := ConfigPairBlockers(localCfg("mlx-lm", "directory", "/m"), localCfg("mlx-lm", "directory", "/m")); len(b) != 1 || b[0] != "engine_family_did_not_change" {
		t.Fatalf("expected same family blocker, got %v", b)
	}
	if b := ConfigPairBlockers(localCfg("vllm", "directory", "/m"), localCfg("llama-cpp", "gguf", "/m.gguf")); len(b) != 1 || b[0] != "unsupported_engine_pair" {
		t.Fatalf("expected unsupported pair blocker, got %v", b)
	}
	if b := ConfigPairBlockers(map[string]any{"engine": map[string]any{"family": "mlx-lm"}}, localCfg("omlx", "directory", "/m")); len(b) != 1 || b[0] != "engine_mode_requires_local_profile" {
		t.Fatalf("expected local profile blocker, got %v", b)
	}
}

func TestComparisonPlanFreezeWriteAndValidationErrors(t *testing.T) {
	fix := buildComparisonFixture(t)

	preview, err := PrepareComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore},
		RightConfigs: []string{fix.rightCore},
		Bundles:      []string{fix.bundleA},
	})
	if err != nil {
		t.Fatalf("PrepareComparisonPlan: %v", err)
	}
	if !IsComparisonPlan(preview) {
		t.Fatal("preview plan should satisfy IsComparisonPlan")
	}
	exp := preview["experiment"].(map[string]any)
	if exp["experiment_id"] != "engine-compare-mlx-lm-vs-omlx" {
		t.Fatalf("derived experiment_id = %v", exp["experiment_id"])
	}
	safety := exp["safety"].(map[string]any)
	if safety["interval_seconds"] != 0.5 || safety["check_environment"] != true || safety["max_external_cpu_percent"] != nil {
		t.Fatalf("unexpected merged safety: %#v", safety)
	}

	outDir := filepath.Join(fix.root, "frozen-out") + string(filepath.Separator)
	written, err := WriteComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore, fix.leftSecond},
		RightConfigs: []string{fix.rightCore, fix.rightSecond},
		Bundles:      []string{fix.bundleA, fix.bundleB},
		ExperimentID: "custom-exp-2b",
		Destination:  outDir,
	})
	if err != nil {
		t.Fatalf("WriteComparisonPlan: %v", err)
	}
	fp, err := ReadFrozenPlan(filepath.Join(fix.root, "frozen-out", "plan.json"))
	if err != nil {
		t.Fatalf("ReadFrozenPlan: %v", err)
	}
	slots, err := ValidateComparisonPlan(fp.Plan, fp.Workloads)
	if err != nil {
		t.Fatalf("ValidateComparisonPlan: %v", err)
	}
	if len(slots) != 12 {
		t.Fatalf("expected 12 slots for 2 bundles x 6 blocks, got %d", len(slots))
	}
	if slots[0].WorkloadID != "block-01-a-core" || slots[1].WorkloadID != "block-01-a-pelican" || slots[11].WorkloadID != "block-06-b-pelican" {
		t.Fatalf("unexpected slot order: first=%+v second=%+v last=%+v", slots[0], slots[1], slots[11])
	}
	if written["plan_sha256"] != fp.Plan["plan_sha256"] {
		t.Fatalf("plan_sha256 mismatch: written=%v read=%v", written["plan_sha256"], fp.Plan["plan_sha256"])
	}

	// Non-overwrite guard.
	_, err = WriteComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore},
		RightConfigs: []string{fix.rightCore},
		Bundles:      []string{fix.bundleA},
		Destination:  filepath.Join(fix.root, "frozen-out"),
	})
	assertContractErr(t, err, "compare_plan.out", "output directory must not exist")

	// Empty explicit experiment_id rejected.
	_, err = PrepareComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:     []string{fix.leftCore},
		RightConfigs:    []string{fix.rightCore},
		Bundles:         []string{fix.bundleA},
		ExperimentID:    "",
		HasExperimentID: true,
	})
	assertContractErr(t, err, "compare_plan.experiment_id", "invalid experiment id")

	// Missing bundle coverage error.
	_, err = PrepareComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore},
		RightConfigs: []string{fix.rightCore, fix.rightSecond},
		Bundles:      []string{fix.bundleA, fix.bundleB},
	})
	assertContractErr(t, err, "compare_plan.bundle", "left configs do not cover the declared bundles; missing ['pelican']")

	// Same engine family rejected.
	_, err = PrepareComparisonPlan(ComparisonPlanOptions{
		LeftConfigs:  []string{fix.leftCore},
		RightConfigs: []string{fix.leftCore},
		Bundles:      []string{fix.bundleA},
	})
	assertContractErr(t, err, "compare_plan.engines", "engine_family_did_not_change")
}
