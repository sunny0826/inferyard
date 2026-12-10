package reporting

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

func TestPublicConfigCheckAndStartupParity(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	pubDir := filepath.Join(tmp, "public")
	if _, err := WritePublicPackage(ctx, fx.PrimaryRun, pubDir); err != nil {
		t.Fatal(err)
	}

	pyVerifyCfgScript := `
import sys
from pathlib import Path
from inferyard.application.types import CommandRequest
from inferyard.application.verification import execute
from inferyard.config.loader import load_config
from inferyard.contracts.validation import json_bytes

loaded = load_config(Path(sys.argv[2]))
code, res = execute(CommandRequest("verify", run=Path(sys.argv[1]), config=loaded))
details = {k: v for k, v in res.details.items() if k != "artifact_type"}
sys.stdout.buffer.write(json_bytes({
    "exit_code": code,
    "matched": details["declared_configuration_matches"],
    "limitations": list(res.limitations),
    "details": details,
}))
`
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
			pyOut := runPython(t, pyVerifyCfgScript, nil, pubDir, tc.cfgPath)
			assertJSONParity(t, "CheckPublicConfig/"+tc.name, map[string]any{
				"exit_code":   exitCode,
				"matched":     matched,
				"limitations": lims,
				"details":     details,
			}, pyOut)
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

func TestPublicPlanByteParityAndErrors(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	pubDir := filepath.Join(tmp, "public")
	if _, err := WritePublicPackage(ctx, fx.PrimaryRun, pubDir); err != nil {
		t.Fatal(err)
	}

	pyPlanScript := `
import sys
from pathlib import Path
from inferyard.application.reporting import execute
from inferyard.application.types import CommandRequest
from inferyard.config.loader import load_config
from inferyard.contracts.validation import json_bytes

loaded = load_config(Path(sys.argv[2]))
code, res = execute(CommandRequest("public-plan", run=Path(sys.argv[1]), config=loaded, out=Path(sys.argv[3])))
assert code == 0, code
sys.stdout.buffer.write(json_bytes({
    "details": res.details,
    "limitations": list(res.limitations),
}))
`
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
			goSnap := snapshotDirBytes(t, planOut)
			if err := os.RemoveAll(planOut); err != nil {
				t.Fatal(err)
			}
			pyOut := runPython(t, pyPlanScript, nil, pubDir, tc.cfgPath, planOut)
			pySnap := snapshotDirBytes(t, planOut)

			assertJSONParity(t, "WritePublicPlan/return/"+tc.name, map[string]any{
				"details":     goLineage,
				"limitations": goLims,
			}, pyOut)

			if len(goSnap) != len(pySnap) {
				t.Fatalf("%s file count mismatch: go=%d py=%d", tc.name, len(goSnap), len(pySnap))
			}
			for rel, pyBytes := range pySnap {
				goBytes, ok := goSnap[rel]
				if !ok {
					t.Fatalf("%s missing file in Go output: %s", tc.name, rel)
				}
				assertBytesParity(t, "WritePublicPlan/"+tc.name+"/"+rel, goBytes, pyBytes)
			}
			for _, mustExist := range []string{
				"reproduction.json",
				"input/config.json", "input/bundle.json", "input/experiment.json",
				"frozen/plan.json", "frozen/experiment.json", "frozen/config.json", "frozen/bundle.json",
			} {
				if _, ok := goSnap[mustExist]; !ok {
					t.Fatalf("%s missing expected artifact %s", tc.name, mustExist)
				}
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
