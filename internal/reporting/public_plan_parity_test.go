package reporting

import (
	"context"
	"path/filepath"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

func TestPublicConfigCheckAndStartup(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	pubDir := filepath.Join(tmp, "public")
	if _, err := WritePublicPackage(ctx, fx.PrimaryRun, pubDir); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		cfgPath  string
		wantCode int
		wantOK   bool
	}{
		{"exact-match", fx.MatchingConfig, 0, true},
		{"relocated-match", fx.RelocatedConfig, 0, true},
		{"mismatch", fx.MismatchConfig, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.LoadConfig(tc.cfgPath)
			if err != nil {
				t.Fatalf("LoadConfig(%s): %v", tc.name, err)
			}
			details, matched, lims, err := CheckPublicConfig(ctx, pubDir, cfg)
			if err != nil {
				t.Fatalf("CheckPublicConfig(%s): %v", tc.name, err)
			}
			if matched != tc.wantOK {
				t.Fatalf("matched=%v want %v (details=%v)", matched, tc.wantOK, details)
			}
			exitCode := 0
			if !matched {
				exitCode = 3
			}
			if exitCode != tc.wantCode {
				t.Fatalf("exitCode=%d want %d", exitCode, tc.wantCode)
			}
			assertCanonicalValid(t, "CheckPublicConfig/"+tc.name, map[string]any{"details": details, "limitations": lims})
		})
	}

	baseCfg, err := config.LoadConfig(fx.MatchingConfig)
	if err != nil {
		t.Fatal(err)
	}
	modelPath := asString(asMap(baseCfg["model"])["local_path"])
	for _, tc := range []struct {
		name string
		args []any
		code string
	}{
		{"missing-model", []any{"--ctx-size", "4096"}, "missing_startup_model_binding"},
		{"duplicate-model", []any{"-m", modelPath, "--model", modelPath}, "duplicate_startup_binding"},
		{"missing-value", []any{"-m"}, "missing_startup_binding"},
		{"flag-value", []any{"-m", "--port", "8080"}, "invalid_startup_binding"},
		{"model-mismatch", []any{"-m", filepath.Join(tmp, "other.gguf")}, "startup_artifact_binding_mismatch"},
		{"non-loopback", []any{"-m", modelPath, "--host", "0.0.0.0"}, "startup_host_not_loopback"},
		{"bad-port", []any{"-m", modelPath, "--port", "65536"}, "invalid_startup_port"},
	} {
		c := deepCopyMap(baseCfg)
		asMap(c["engine"])["startup_args"] = tc.args
		if _, err := portableStartup(c); !evidence.IsEvidenceCode(err, tc.code) {
			t.Fatalf("portableStartup(%s): expected %s, got %v", tc.name, tc.code, err)
		}
	}

	// Unknown field in locally_required_sha256 rejected with unknown_public_required_field.
	candDoc, err := evidence.ReadJSONObject(filepath.Join(pubDir, "candidate.json"))
	if err != nil {
		t.Fatal(err)
	}
	badReqDir := filepath.Join(tmp, "bad-req-field")
	badReqCand := deepCopyMap(candDoc)
	asMap(asMap(badReqCand["reproduction"])["locally_required_sha256"])["generation.temperature"] = "0000000000000000000000000000000000000000000000000000000000000000"
	writeResignedPublicPkg(t, badReqDir, badReqCand, publicPolicy, nil)
	if _, _, _, err := CheckPublicConfig(ctx, badReqDir, baseCfg); !evidence.IsEvidenceCode(err, "unknown_public_required_field") {
		t.Fatalf("expected unknown_public_required_field, got %v", err)
	}
}

func TestPublicPlanWriteAndErrors(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	pubDir := filepath.Join(tmp, "public")
	if _, err := WritePublicPackage(ctx, fx.PrimaryRun, pubDir); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		cfgPath string
	}{
		{"matching", fx.MatchingConfig},
		{"relocated", fx.RelocatedConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planOut := filepath.Join(tmp, "plan-"+tc.name)
			goLineage, goLims, err := WritePublicPlan(ctx, pubDir, tc.cfgPath, planOut)
			if err != nil {
				t.Fatalf("WritePublicPlan(%s): %v", tc.name, err)
			}
			assertCanonicalValid(t, "WritePublicPlan/"+tc.name, map[string]any{"details": goLineage, "limitations": goLims})

			goSnap := snapshotDirBytes(t, planOut)
			for _, mustExist := range []string{
				"reproduction.json",
				"input/config.json", "input/bundle.json", "input/experiment.json",
				"frozen/plan.json", "frozen/experiment.json", "frozen/config.json", "frozen/bundle.json",
			} {
				if _, ok := goSnap[mustExist]; !ok {
					t.Fatalf("%s missing expected artifact %s", tc.name, mustExist)
				}
			}
			if _, err := config.ReadFrozenPlan(filepath.Join(planOut, "frozen", "plan.json")); err != nil {
				t.Fatalf("%s frozen/plan.json invalid: %v", tc.name, err)
			}
		})
	}

	if _, _, err := WritePublicPlan(ctx, pubDir, fx.MismatchConfig, filepath.Join(tmp, "plan-mismatch")); !evidence.IsEvidenceCode(err, "public_local_configuration_mismatch") {
		t.Fatalf("expected public_local_configuration_mismatch, got %v", err)
	}

	oldScorerDir := filepath.Join(tmp, "pub-old-scorer")
	candDoc, err := evidence.ReadJSONObject(filepath.Join(pubDir, "candidate.json"))
	if err != nil {
		t.Fatal(err)
	}
	modCand := deepCopyMap(candDoc)
	asMap(asMap(modCand["reproduction"])["definitions"])["scoring"] = "phase2.v2"
	writeResignedPublicPkg(t, oldScorerDir, modCand, publicPolicy, nil)
	if _, _, err := WritePublicPlan(ctx, oldScorerDir, fx.MatchingConfig, filepath.Join(tmp, "plan-old-scorer")); !evidence.IsEvidenceCode(err, "public_plan_scorer_source_mismatch") {
		t.Fatalf("expected public_plan_scorer_source_mismatch, got %v", err)
	}
}
