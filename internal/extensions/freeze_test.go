package extensions

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestFreezeExtensionAllProtocolsAndParity(t *testing.T) {
	fx := writeTestConfigAndBundle(t, "http://127.0.0.1:18080", 2, "")
	bCases, _ := strictMapSlice(fx.Bundle["cases"])
	caseIDs := []string{asString(bCases[0]["case_id"]), asString(bCases[1]["case_id"])}
	trialPlanPath, trialPlan := writeTrialPlanFile(t, fx.Root, fx.Config, fx.Bundle, caseIDs)
	trials, _ := strictMapSlice(trialPlan["trials"])
	trialID := asString(trials[0]["trial_id"])

	specs := map[string]map[string]any{
		"closed_concurrency.v1": {
			"schema_version":          int64(evidence.SchemaVersion),
			"definition":              "closed_concurrency.v1",
			"case_ids":                caseIDs,
			"concurrency":             int64(2),
			"server_slots":            int64(2),
			"timeout_seconds":         10.0,
			"drain_timeout_seconds":   1.0,
			"max_wall_seconds":        60.0,
			"latency_limit_ms":        5000.0,
			"require_quality":         true,
			"max_dispatch_delay_ns":   int64(1_000_000_000),
			"max_client_cpu_fraction": 0.5,
		},
		"native_tools.v1": {
			"schema_version":  int64(evidence.SchemaVersion),
			"definition":      "native_tools.v1",
			"timeout_seconds": 10.0,
			"max_calls":       int64(4),
			"max_rounds":      int64(4),
			"track":           "capability_diagnostic",
			"cases": []map[string]any{{
				"case_id":            "t-add",
				"prompt":             "2+3",
				"expected_tool":      "add",
				"expected_arguments": map[string]any{"a": int64(2), "b": int64(3)},
				"expected_final":     "5",
			}},
		},
		"total_observer_control.v1": {
			"schema_version":   int64(evidence.SchemaVersion),
			"definition":       "total_observer_control.v1",
			"case_ids":         caseIDs,
			"tolerance_ratio":  0.05,
			"max_wall_seconds": 120.0,
			"max_guard_gap_ns": int64(2_000_000_000),
		},
		"total_observer_control.v2": {
			"schema_version":    int64(evidence.SchemaVersion),
			"definition":        "total_observer_control.v2",
			"case_ids":          caseIDs,
			"tolerance_ratio":   0.05,
			"max_wall_seconds":  120.0,
			"max_guard_gap_ns":  int64(2_000_000_000),
			"trial_plan_path":   trialPlanPath,
			"trial_plan_sha256": trialPlan["plan_sha256"],
			"trial_id":          trialID,
		},
	}

	for name, spec := range specs {
		t.Run(name, func(t *testing.T) {
			specPath := filepath.Join(t.TempDir(), "spec.json")
			raw, _ := canonicaljson.MarshalCompact(spec)
			mustWriteFile(t, specPath, raw)

			goOut := filepath.Join(t.TempDir(), "go-plan")
			res := FreezeExtension(context.Background(), FreezeOptions{
				SpecPath:   specPath,
				ConfigPath: fx.ConfigPath,
				OutDir:     goOut,
			})
			if res.ExitCode != 0 || res.Status != "frozen" || res.Command != "extension freeze" {
				t.Fatalf("FreezeExtension(%s) failed: %+v", name, res)
			}
			pyOut := filepath.Join(t.TempDir(), "py-plan")
			pyCode, pyPayload := runPyExtCLI(t, "extension", "freeze", "--spec", specPath, "--config", fx.ConfigPath, "--out", pyOut)
			if pyCode != 0 {
				t.Fatalf("python freeze(%s) failed: code=%d payload=%v", name, pyCode, pyPayload)
			}
			pyPlanBytes, err := os.ReadFile(filepath.Join(pyOut, "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			goPlanBytes, err := os.ReadFile(filepath.Join(goOut, "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(goPlanBytes) != string(pyPlanBytes) {
				t.Fatalf("plan.json mismatch for %s:\nGO: %s\nPY: %s", name, string(goPlanBytes), string(pyPlanBytes))
			}
			assertJSONParity(t, name+" details", res.Details, pyPlanBytes)
		})
	}
}

func TestFreezeExtensionRawPathNonOverwriteAndErrors(t *testing.T) {
	fx := writeTestConfigAndBundle(t, "http://127.0.0.1:18080", 1, "")
	bCases, _ := strictMapSlice(fx.Bundle["cases"])
	cid := asString(bCases[0]["case_id"])
	spec := map[string]any{
		"schema_version":          int64(evidence.SchemaVersion),
		"definition":              "closed_concurrency.v1",
		"case_ids":                []string{cid},
		"concurrency":             int64(1),
		"server_slots":            int64(1),
		"timeout_seconds":         5.0,
		"drain_timeout_seconds":   1.0,
		"max_wall_seconds":        30.0,
		"latency_limit_ms":        5000.0,
		"require_quality":         false,
		"max_dispatch_delay_ns":   int64(1_000_000_000),
		"max_client_cpu_fraction": 0.5,
	}
	// Preserve leading/trailing whitespace in raw path without TrimSpace.
	spacedDir := filepath.Join(t.TempDir(), " spaced dir ")
	specPath := filepath.Join(spacedDir, "spec.json")
	raw, _ := canonicaljson.MarshalCompact(spec)
	mustWriteFile(t, specPath, raw)
	outDir := filepath.Join(spacedDir, " out ")
	res := FreezeExtension(context.Background(), FreezeOptions{
		SpecPath:   specPath,
		ConfigPath: fx.ConfigPath,
		OutDir:     outDir,
	})
	if res.ExitCode != 0 {
		t.Fatalf("spaced path freeze failed: %+v", res)
	}
	// Second freeze to existing outDir must fail without overwriting plan.json.
	resDup := FreezeExtension(context.Background(), FreezeOptions{
		SpecPath:   specPath,
		ConfigPath: fx.ConfigPath,
		OutDir:     outDir,
	})
	if resDup.ExitCode != 4 || resDup.Status != "error" {
		t.Fatalf("expected non-overwrite failure, got %+v", resDup)
	}
	// Symlink output directory rejected.
	if goruntime.GOOS != "windows" {
		realTarget := filepath.Join(t.TempDir(), "real-out")
		linkOut := filepath.Join(t.TempDir(), "link-out")
		if err := os.Symlink(realTarget, linkOut); err != nil {
			t.Fatal(err)
		}
		resLink := FreezeExtension(context.Background(), FreezeOptions{
			SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: linkOut,
		})
		if resLink.ExitCode != 4 || resLink.Status != "error" {
			t.Fatalf("expected symlink out rejection, got %+v", resLink)
		}
	}
	// Cancelled context returns 130/interrupted.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	resCancel := FreezeExtension(cCtx, FreezeOptions{SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: filepath.Join(t.TempDir(), "c")})
	if resCancel.ExitCode != 130 || resCancel.Status != "interrupted" {
		t.Fatalf("expected cancelled 130, got %+v", resCancel)
	}
	// Unknown case absent from bundle rejected.
	badSpec := deepCopyMap(spec)
	badSpec["case_ids"] = []string{"nonexistent-case"}
	badPath := filepath.Join(t.TempDir(), "bad.json")
	badRaw, _ := canonicaljson.MarshalCompact(badSpec)
	mustWriteFile(t, badPath, badRaw)
	resBad := FreezeExtension(context.Background(), FreezeOptions{SpecPath: badPath, ConfigPath: fx.ConfigPath, OutDir: filepath.Join(t.TempDir(), "b")})
	if resBad.ExitCode != 4 || len(resBad.Limitations) == 0 || resBad.Limitations[0] != "extension_case_absent_from_reviewed_bundle" {
		t.Fatalf("expected absent case error, got %+v", resBad)
	}
}
