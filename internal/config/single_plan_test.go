package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	pySinglePlanScript = `
import json, sys
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.validation import json_bytes
p = json.loads(sys.stdin.read())
sys.stdout.buffer.write(json_bytes(compile_single_plan(p["config"], p["bundle"], experiment_id=p.get("experiment_id"))))
`
	pyContractErrScript = `
import json, sys
from inferyard.config.context_speed_plan import experiment_for
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError
p = json.loads(sys.stdin.read())
try:
    if sys.argv[1] == "single":
        compile_single_plan(p["config"], p["bundle"], experiment_id=p.get("experiment_id"))
    else:
        experiment_for(p["config"], p["bundle"])
except ContractError as exc:
    sys.stdout.buffer.write(json_bytes({"field": exc.path, "reason": exc.reason}))
    raise SystemExit(0)
raise SystemExit("expected ContractError")
`
	pyCSFreezeScript = `
import sys, uuid
from pathlib import Path
from types import SimpleNamespace
from inferyard.config.context_speed_plan import freeze
from inferyard.config.loader import load_config
from inferyard.contracts.validation import json_bytes
uuid.uuid4 = lambda: SimpleNamespace(hex=sys.argv[3])
sys.stdout.buffer.write(json_bytes(freeze(load_config(Path(sys.argv[1])), Path(sys.argv[2]) if sys.argv[2] else None)))
`
	pyReadPlanScript = `
import sys
from pathlib import Path
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.contracts.validation import json_bytes
plan, loaded = read_frozen_plan(Path(sys.argv[1]))
sys.stdout.buffer.write(json_bytes({"plan": plan, "configs": {k: v.config.to_dict() for k, v in loaded.items()}}))
`
)

var singleUUIDRe = regexp.MustCompile(`^single-[0-9a-f]{32}$`)

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func loadFixtureConfig(t *testing.T) *LoadedConfig {
	t.Helper()
	loaded, err := LoadConfigWithBundle(filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml"))
	mustOK(t, err)
	return loaded
}

func writeCSFixture(t *testing.T, dir string, ctxSize int64, mutate func(map[string]any)) (string, *LoadedConfig) {
	t.Helper()
	mustOK(t, os.MkdirAll(dir, 0o755))
	rawBundle, err := bundles.BundleBytes("zh-context-speed")
	mustOK(t, err)
	bundlePath := filepath.Join(dir, "zh-context-speed.json")
	mustOK(t, os.WriteFile(bundlePath, rawBundle, 0o644))
	cfg := deepCopyMap(loadFixtureConfig(t).Config)
	cfg["bundle"] = map[string]any{"path": bundlePath, "version": ContextSpeedBundleVersion}
	cfg["generation"] = ContextSpeedGeneration()
	cond := cfg["conditions"].(map[string]any)
	cond["context_size"], cond["slots"], cond["cache_policy"] = ctxSize, int64(1), "disabled"
	ex := cfg["execution"].(map[string]any)
	ex["repeats"], ex["concurrency"], ex["warmup_count"], ex["order"] = int64(1), int64(1), int64(0), "fixed"
	ex["timeout_seconds"] = int64(12)
	cfg["engine"].(map[string]any)["startup_args"] = []any{
		"-m", cfg["model"].(map[string]any)["local_path"],
		"-c", strconv.FormatInt(ctxSize, 10), "-np", "1", "--reasoning", "off",
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
	}
	if mutate != nil {
		mutate(cfg)
	}
	rendered, err := RenderTOML(cfg)
	mustOK(t, err)
	cfgPath := filepath.Join(dir, "speed.toml")
	mustOK(t, os.WriteFile(cfgPath, []byte(rendered), 0o644))
	loaded, err := LoadConfigWithBundle(cfgPath)
	mustOK(t, err)
	return cfgPath, loaded
}

func collectDirFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	mustOK(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		files[filepath.ToSlash(rel)] = raw
		return nil
	}))
	return files
}

func TestSinglePlanCompileAndParity(t *testing.T) {
	legacy := loadFixtureConfig(t)
	local, err := LoadConfigWithBundle(buildLlamaCppCandidateFixture(t, t.TempDir()).candidatePath)
	mustOK(t, err)
	envCfg := deepCopyMap(legacy.Config)
	envCfg["conditions"].(map[string]any)["environment_admission"] = map[string]any{
		"definition": "environment-admission.v2", "required_fields": []any{"ac_online", "profile"},
	}
	rawCS, err := bundles.BundleBytes("zh-context-speed")
	mustOK(t, err)
	csBundle, err := bundles.ValidateBundleBytes(rawCS)
	mustOK(t, err)
	floatPerf := deepCopyMap(legacy.Config)
	floatPerf["execution"].(map[string]any)["timeout_seconds"] = float64(12.5)
	floatPerf["execution"].(map[string]any)["warmup_count"] = int64(2)
	floatPerf["telemetry"].(map[string]any)["baseline_seconds"] = float64(1.25)

	for _, tc := range []struct {
		name, expID string
		cfg, bundle map[string]any
	}{
		{"legacy-quality", "single-parity-legacy-01", legacy.Config, legacy.Bundle},
		{"local-safety", "single-parity-local-01", local.Config, local.Bundle},
		{"environment-admission", "single-parity-env-01", envCfg, legacy.Bundle},
		{"perf-float-budgets", "single-parity-perf-01", floatPerf, csBundle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgBefore, _ := canonicaljson.MarshalCompact(tc.cfg)
			bndBefore, _ := canonicaljson.MarshalCompact(tc.bundle)
			goPlan, err := CompileSinglePlan(tc.cfg, tc.bundle, tc.expID)
			mustOK(t, err)
			inBytes, _ := canonicaljson.MarshalCompact(map[string]any{
				"config": tc.cfg, "bundle": tc.bundle, "experiment_id": tc.expID,
			})
			assertJSONParity(t, "single("+tc.name+")", goPlan, runPython(t, pySinglePlanScript, inBytes))
			cfgAfter, _ := canonicaljson.MarshalCompact(tc.cfg)
			bndAfter, _ := canonicaljson.MarshalCompact(tc.bundle)
			if !bytes.Equal(cfgBefore, cfgAfter) || !bytes.Equal(bndBefore, bndAfter) {
				t.Fatalf("%s: mutated inputs", tc.name)
			}
		})
	}

	p1, err := CompileSinglePlan(legacy.Config, legacy.Bundle, "")
	mustOK(t, err)
	p2, err := CompileSinglePlan(legacy.Config, legacy.Bundle, "")
	mustOK(t, err)
	id1 := stringVal(p1["experiment"].(map[string]any)["experiment_id"])
	id2 := stringVal(p2["experiment"].(map[string]any)["experiment_id"])
	if !singleUUIDRe.MatchString(id1) || !singleUUIDRe.MatchString(id2) || id1 == id2 {
		t.Fatalf("generated ids: %q vs %q", id1, id2)
	}
	if _, ok := p1["total_budget_seconds"].(int64); !ok {
		t.Fatalf("total_budget_seconds = %T, want int64", p1["total_budget_seconds"])
	}
}

func TestSinglePlanErrorsAndPlanFromExperiment(t *testing.T) {
	loaded := loadFixtureConfig(t)
	badCfg, badBnd := deepCopyMap(loaded.Config), deepCopyMap(loaded.Bundle)
	badCfg["schema_version"], badBnd["schema_version"] = int64(2), int64(2)

	for _, tc := range []struct {
		name        string
		cfg, bundle map[string]any
	}{
		{"bad-config-version", badCfg, loaded.Bundle},
		{"bad-bundle-version", loaded.Config, badBnd},
		{"nil-config", nil, loaded.Bundle},
		{"nil-bundle", loaded.Config, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, goErr := CompileSinglePlan(tc.cfg, tc.bundle, "single-err-test")
			var ce *evidence.ContractError
			if !errors.As(goErr, &ce) {
				t.Fatalf("got %v, want *ContractError", goErr)
			}
			inBytes, _ := canonicaljson.MarshalCompact(map[string]any{
				"config": tc.cfg, "bundle": tc.bundle, "experiment_id": "single-err-test",
			})
			assertJSONParity(t, "single_err("+tc.name+")",
				map[string]any{"field": ce.Field, "reason": ce.Reason},
				runPython(t, pyContractErrScript, inBytes, "single"))
		})
	}

	srcDir := filepath.Join(t.TempDir(), " exp dir ")
	mustOK(t, os.MkdirAll(srcDir, 0o755))
	_, bndRaw := writeTestBundle(t, srcDir)
	rawTOML, err := os.ReadFile(filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml"))
	mustOK(t, err)
	cfgText := strings.Replace(string(rawTOML), `path = "../contracts/bundle.valid.json"`, `path = "bundle.json"`, 1)
	mustOK(t, os.WriteFile(filepath.Join(srcDir, "config.toml"), []byte(cfgText), 0o644))
	bdoc, err := bundles.ValidateBundleBytes(bndRaw)
	mustOK(t, err)
	var caseIDs []string
	for _, rc := range bdoc["cases"].([]any) {
		caseIDs = append(caseIDs, rc.(map[string]any)["case_id"].(string))
	}
	exp := buildValidExperimentMap(t, "config.toml", evidence.SHA256Bytes([]byte(cfgText)), "bundle.json", evidence.SHA256Bytes(bndRaw), caseIDs, "fixed", nil)
	expPath, _ := writeCanonicalJSONFile(t, filepath.Join(srcDir, "experiment.json"), exp)

	preview, err := PlanFromExperiment(expPath, "")
	mustOK(t, err)
	outDir := filepath.Join(t.TempDir(), " out dir ")
	frozen, err := PlanFromExperiment(expPath, outDir)
	mustOK(t, err)
	if preview["plan_sha256"] != frozen["plan_sha256"] {
		t.Fatalf("preview vs frozen hash mismatch")
	}
	if rb, err := ReadFrozenPlan(filepath.Join(outDir, "plan.json")); err != nil || rb.Plan["plan_sha256"] != frozen["plan_sha256"] {
		t.Fatalf("ReadFrozenPlan err=%v", err)
	}
}

func TestContextSpeedPlanPrepareWriteAndParity(t *testing.T) {
	const fixedHex = "0123456789abcdef0123456789abcdef"
	fixedExpID := "single-" + fixedHex

	for _, tc := range []struct {
		name, dirName string
		ctxSize       int64
		symlink       bool
		mutate        func(map[string]any)
	}{
		{"64k-int-symlink", " cfg 64k ", 65536, true, nil},
		{"128k-float", "cfg-128k", 131072, false, func(cfg map[string]any) {
			cfg["execution"].(map[string]any)["timeout_seconds"] = float64(3.5)
			cfg["telemetry"].(map[string]any)["baseline_seconds"] = float64(1.5)
		}},
		{"256k-int", "cfg-256k", 262144, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseTmp := t.TempDir()
			cfgPath, _ := writeCSFixture(t, filepath.Join(baseTmp, tc.dirName), tc.ctxSize, tc.mutate)
			usePath := cfgPath
			if tc.symlink {
				linkDir := filepath.Join(baseTmp, "link-dir")
				mustOK(t, os.MkdirAll(linkDir, 0o755))
				usePath = filepath.Join(linkDir, "linked.toml")
				mustOK(t, os.Symlink(cfgPath, usePath))
			}

			unusedOut := filepath.Join(baseTmp, "should-not-exist")
			goPreview, err := PrepareContextSpeedPlan(ContextSpeedPlanOptions{
				ConfigPath: usePath, OutDir: unusedOut, ExperimentID: fixedExpID,
			})
			mustOK(t, err)
			if _, statErr := os.Stat(unusedOut); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("PrepareContextSpeedPlan created OutDir")
			}
			assertJSONParity(t, "cs_prepare("+tc.name+")", goPreview,
				runPython(t, pyCSFreezeScript, nil, usePath, "", fixedHex))

			goOut, pyOut := filepath.Join(baseTmp, " go-out "), filepath.Join(baseTmp, "py-out")
			goFrozen, err := WriteContextSpeedPlan(ContextSpeedPlanOptions{
				ConfigPath: usePath, OutDir: goOut, ExperimentID: fixedExpID,
			})
			mustOK(t, err)
			assertJSONParity(t, "cs_write("+tc.name+")", goFrozen,
				runPython(t, pyCSFreezeScript, nil, usePath, pyOut, fixedHex))

			goFiles, pyFiles := collectDirFiles(t, goOut), collectDirFiles(t, pyOut)
			if len(goFiles) != len(pyFiles) {
				t.Fatalf("file count: go=%d py=%d", len(goFiles), len(pyFiles))
			}
			for rel, pyRaw := range pyFiles {
				if !bytes.Equal(goFiles[rel], pyRaw) {
					t.Fatalf("file %s differs byte-for-byte", rel)
				}
			}
			var pyRead map[string]any
			mustOK(t, json.Unmarshal(runPython(t, pyReadPlanScript, nil, filepath.Join(goOut, "plan.json")), &pyRead))
			if goRead, err := ReadFrozenPlan(filepath.Join(pyOut, "plan.json")); err != nil || goRead.Plan["plan_sha256"] != goFrozen["plan_sha256"] {
				t.Fatalf("cross-read err=%v", err)
			}
		})
	}

	cfgPath, loaded := writeCSFixture(t, t.TempDir(), 65536, nil)
	genPlan, err := PrepareContextSpeedPlan(ContextSpeedPlanOptions{ConfigPath: cfgPath})
	mustOK(t, err)
	if id := stringVal(genPlan["experiment"].(map[string]any)["experiment_id"]); !singleUUIDRe.MatchString(id) {
		t.Fatalf("auto id = %q", id)
	}
	if trials, _ := asSlice(genPlan["trials"]); len(trials) != 5 {
		t.Fatalf("trials = %d, want 5", len(trials))
	}
	origPath := loaded.Config["bundle"].(map[string]any)["path"]
	_, err = PrepareContextSpeedPlan(ContextSpeedPlanOptions{Loaded: loaded})
	mustOK(t, err)
	if loaded.Config["bundle"].(map[string]any)["path"] != origPath {
		t.Fatalf("mutated Loaded.Config")
	}
}

func TestContextSpeedPlanErrorsParity(t *testing.T) {
	_, csLoaded := writeCSFixture(t, t.TempDir(), 65536, nil)
	quality := loadFixtureConfig(t)
	local, err := LoadConfigWithBundle(buildLlamaCppCandidateFixture(t, t.TempDir()).candidatePath)
	mustOK(t, err)
	mod := func(src map[string]any, fn func(map[string]any)) map[string]any {
		c := deepCopyMap(src)
		fn(c)
		return c
	}

	for _, tc := range []struct {
		name        string
		cfg, bundle map[string]any
	}{
		{"unsupported-context", mod(csLoaded.Config, func(c map[string]any) {
			c["conditions"].(map[string]any)["context_size"] = int64(4096)
		}), csLoaded.Bundle},
		{"quality-bundle", mod(quality.Config, func(c map[string]any) {
			c["conditions"].(map[string]any)["context_size"] = int64(65536)
		}), quality.Bundle},
		{"local-engine-adapter", mod(local.Config, func(c map[string]any) {
			c["conditions"].(map[string]any)["context_size"] = int64(65536)
			c["bundle"].(map[string]any)["version"] = ContextSpeedBundleVersion
		}), csLoaded.Bundle},
		{"wrong-max-tokens", mod(csLoaded.Config, func(c map[string]any) {
			c["generation"].(map[string]any)["max_tokens"] = int64(512)
		}), csLoaded.Bundle},
		{"cache-not-disabled", mod(csLoaded.Config, func(c map[string]any) {
			c["conditions"].(map[string]any)["cache_policy"] = "unknown"
		}), csLoaded.Bundle},
		{"bad-startup-args", mod(csLoaded.Config, func(c map[string]any) {
			c["engine"].(map[string]any)["startup_args"] = []any{"-m", "/m.gguf", "-c", "65536"}
		}), csLoaded.Bundle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, goErr := ContextSpeedExperiment(tc.cfg, tc.bundle, "single-cs-err")
			var ce *evidence.ContractError
			if !errors.As(goErr, &ce) {
				t.Fatalf("got %v, want *ContractError", goErr)
			}
			inBytes, _ := canonicaljson.MarshalCompact(map[string]any{"config": tc.cfg, "bundle": tc.bundle})
			assertJSONParity(t, "cs_err("+tc.name+")",
				map[string]any{"field": ce.Field, "reason": ce.Reason},
				runPython(t, pyContractErrScript, inBytes, "cs"))
		})
	}

	var ce *evidence.ContractError
	if _, err := PrepareContextSpeedPlan(ContextSpeedPlanOptions{}); !errors.As(err, &ce) {
		t.Fatalf("empty ConfigPath err = %v", err)
	}
	if _, err := WriteContextSpeedPlan(ContextSpeedPlanOptions{Loaded: csLoaded}); !errors.As(err, &ce) {
		t.Fatalf("empty OutDir err = %v", err)
	}
	if _, err := WriteContextSpeedPlan(ContextSpeedPlanOptions{Loaded: csLoaded, OutDir: t.TempDir()}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing OutDir err = %v", err)
	}
}
