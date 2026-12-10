package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

const publicCLIFixturePy = `
import json, sys
from copy import deepcopy
from pathlib import Path
from inferyard import SCHEMA_VERSION
from inferyard.analysis.scoring import ScoringContext
from inferyard.bundles.registry import bundle_bytes
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.config.toml_writer import render
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal

base = Path(sys.argv[1]).resolve()
core = json.loads(bundle_bytes("zh-core").decode("utf-8"))
bundle = {**deepcopy(core), "schema_version": SCHEMA_VERSION, "cases": [deepcopy(core["cases"][0])]}
bpath, model, tmpl = base / "b.json", base / "m.gguf", base / "t.jinja"
bpath.write_bytes(json_bytes(bundle)); model.write_bytes(b"gguf"); tmpl.write_text("{{messages}}")
cfg = load_config(Path("cli/tests/fixtures/config/valid.toml")).config.to_dict()
cfg["schema_version"] = SCHEMA_VERSION
cfg["model"].update(display_name="pub-cli", local_path=str(model), template_path=str(tmpl))
cfg["engine"]["startup_args"] = ["-m", str(model), "--chat-template-file", str(tmpl), "--host", "127.0.0.1", "--port", "8080"]
cfg["bundle"].update(path=str(bpath), version=bundle["version"])
cfg["generation"]["seed_support"] = "supported"
cfg["conditions"].update(cache_policy="disabled", model_loaded=True, epp="e1")
cfg["output"]["root"] = str(base / "runs")
plan = compile_single_plan(cfg, bundle)
st = TrialJournal(base / "runs", plan, plan["trials"][0]["trial_id"], cfg, bundle, run_id="r1", execution_mode="single", scoring_context=ScoringContext())
env = {"platform": "Linux", "architecture": "x86_64", "kernel": "k", "os_release": {"ID": "f", "VERSION_ID": "1"}, "cpu_flags": ["f"], "scaling_driver": "d", "cpu_model": "C", "logical_cpus": 4, "memory_total_bytes": 16*1024**3, "ac_online": True, "profile": "balanced", "governor": "powersave", "epp": "e1", "swap_pages": {"pswpin": 0, "pswpout": 0}}
st.observe("environment", deepcopy(env), stage="start")
st.observe("environment", deepcopy(env), stage="end")
st.event("run_stopped", "finalizing", None, {"reason": "user_cancelled"}, monotonic_ns=10**9)
st.seal(); st.close()
mc, xc = base / "ok.toml", base / "bad.toml"
mc.write_text(render(cfg), encoding="utf-8")
bad = deepcopy(cfg); bad["conditions"]["threads"] += 1
xc.write_text(render(bad), encoding="utf-8")
print(json.dumps({"sealed_run": str(st.path.resolve()), "matching_config": str(mc), "mismatch_config": str(xc)}))
`

func TestSafeReasonExactSetAndFilteringParity(t *testing.T) {
	root := repoRoot(t)
	rawPy := runPyScript(t, root, `import json; from inferyard.contracts.error_reasons import SAFE_REASONS; print(json.dumps(sorted(SAFE_REASONS)))`)
	var pyReasons []string
	if err := json.Unmarshal(rawPy, &pyReasons); err != nil {
		t.Fatalf("parse SAFE_REASONS: %v", err)
	}
	pySet := make(map[string]struct{}, len(pyReasons))
	for _, r := range pyReasons {
		pySet[r] = struct{}{}
		if _, ok := safeReasons[r]; !ok {
			t.Errorf("Go safeReasons missing %q", r)
		}
	}
	for r := range safeReasons {
		if _, ok := pySet[r]; !ok {
			t.Errorf("Go safeReasons extra %q", r)
		}
	}

	for _, tc := range [][3]string{
		{"public_local_configuration_mismatch", "evidence_error", "public_local_configuration_mismatch"},
		{"windows_phase2_live_not_supported", "preflight_blocked", "windows_phase2_live_not_supported"},
		{"conflicting_verify_artifacts:batch,run", "evidence_error", "conflicting_verify_artifacts"},
		{"invalid_artifact_version:result.json", "evidence_error", "invalid_artifact_version"},
		{" invalid_json : detail", "evidence_error", "invalid_json"},
		{"engine_fit_manifest_hash", "evidence_error", "evidence_error"},
		{"engine_fit_manifest_hash:manifest.json", "evidence_error", "evidence_error"},
		{"unregistered_reason", "preflight_blocked", "preflight_blocked"},
		{":invalid_json", "evidence_error", "evidence_error"},
		{"", "evidence_error", "evidence_error"},
	} {
		if got := safeReason(tc[0], tc[1]); got != tc[2] {
			t.Errorf("safeReason(%q,%q)=%q want %q", tc[0], tc[1], got, tc[2])
		}
	}

	for _, tc := range []struct {
		name, wantStatus, wantLim, wantErr string
		err                                error
		wantCode                           int
	}{
		{"ev_safe", "error", "public_hash_mismatch", "evidence integrity or storage error", evidence.NewEvidenceError("public_hash_mismatch"), 4},
		{"ev_colon", "error", "conflicting_verify_artifacts", "evidence integrity or storage error", evidence.NewEvidenceError("conflicting_verify_artifacts:batch,run"), 4},
		{"ev_fallback", "error", "evidence_error", "evidence integrity or storage error", evidence.NewEvidenceError("engine_fit_manifest_hash"), 4},
		{"an_fallback", "error", "evidence_error", "evidence integrity or storage error", &analysis.EvidenceError{Code: "engine_fit_manifest_hash"}, 4},
		{"pf_colon", "blocked", "invalid_artifact_version", "preflight blocked", &evidence.PreflightError{Code: "invalid_artifact_version:result.json"}, 2},
		{"pf_fallback", "blocked", "preflight_blocked", "preflight blocked", &evidence.PreflightError{Code: "engine_fit_manifest_hash"}, 2},
		{"pf_windows", "blocked", "windows_phase2_live_not_supported", "Windows live experiments are not supported yet", &evidence.PreflightError{Code: "windows_phase2_live_not_supported"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := captureStdoutStderr(t, func() int { return handleContractOrIOError("public plan", tc.err) })
			var doc map[string]any
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatalf("json: %v (%s)", err, out)
			}
			lims, _ := doc["limitations"].([]any)
			if code != tc.wantCode || doc["status"] != tc.wantStatus || doc["details"] != nil || len(lims) != 1 || lims[0] != tc.wantLim || !strings.Contains(string(errOut), tc.wantErr) {
				t.Errorf("got code=%d doc=%v err=%q", code, doc, errOut)
			}
		})
	}
}

func TestW1b2bPublicCLICrossLanguageParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")

	var fx map[string]string
	if err := json.Unmarshal(runPyScript(t, root, publicCLIFixturePy, canonicalTempDir(t)), &fx); err != nil {
		t.Fatalf("fixtures: %v", err)
	}
	tmp := canonicalTempDir(t)

	t.Run("help_and_invalid_args", func(t *testing.T) {
		for _, args := range [][]string{
			{"public", "--help"}, {"public", "-h"},
			{"public", "package", "--help"}, {"public", "package", "-h"}, {"public", "package", "--run", fx["sealed_run"], "--help"},
			{"public", "plan", "--help"}, {"public", "plan", "-h"}, {"public", "plan", "--run", fx["sealed_run"], "--config", fx["matching_config"], "--help"},
		} {
			gc, goOut, ge := runCLI(t, root, env, goBin, args...)
			pc, pyOut, pe := runPyInferyard(t, root, env, args...)
			if gc != 0 || pc != 0 || len(goOut) == 0 || len(pyOut) == 0 || len(ge) != 0 || len(pe) != 0 {
				t.Errorf("%v: go=(%d,%d,%q) py=(%d,%d,%q)", args, gc, len(goOut), ge, pc, len(pyOut), pe)
			}
		}
		for _, args := range [][]string{
			{"public"}, {"public", "unknown"}, {"public", "package"}, {"public", "package", "--run", fx["sealed_run"]},
			{"public", "package", "--", "--help"}, {"public", "plan"},
			{"public", "plan", "--run", fx["sealed_run"], "--out", filepath.Join(tmp, "unused")},
			{"public", "plan", "--", "--help"},
		} {
			gc, goOut, ge := runCLI(t, root, env, goBin, args...)
			pc, pyOut, _ := runPyInferyard(t, root, env, args...)
			var gd, pd map[string]any
			if gc != 2 || pc != 2 || len(ge) == 0 || json.Unmarshal(goOut, &gd) != nil || json.Unmarshal(pyOut, &pd) != nil {
				t.Fatalf("%v: go=(%d,%q,%s) py=(%d,%s)", args, gc, ge, goOut, pc, pyOut)
			}
			if gd["status"] != "blocked" || pd["status"] != "blocked" || gd["completeness"] != "incomplete" || !strings.Contains(string(goOut), `"invalid_input"`) || !strings.Contains(string(pyOut), `"invalid_input"`) {
				t.Errorf("%v mismatch: go=%s py=%s", args, goOut, pyOut)
			}
		}
	})

	goPub, pyPub := filepath.Join(tmp, "pub-go"), filepath.Join(tmp, "pub-py")
	t.Run("public_package_parity", func(t *testing.T) {
		gc, goOut, ge := runCLI(t, root, env, goBin, "public", "package", "--run", fx["sealed_run"], "--out", goPub)
		pc, pyOut, pe := runPyInferyard(t, root, env, "public", "package", "--run", fx["sealed_run"], "--out", pyPub)
		if gc != 0 || pc != 0 || len(ge) != 0 || len(pe) != 0 {
			t.Fatalf("codes: go=(%d,%q) py=(%d,%q)", gc, ge, pc, pe)
		}
		gCanon, pCanon := canonicalizeJSON(t, "go pkg", goOut), canonicalizeJSON(t, "py pkg", pyOut)
		if gCanon != pCanon || !strings.Contains(gCanon, `"command":"public package"`) || !strings.Contains(gCanon, `"evidence_dir":null`) {
			t.Fatalf("stdout mismatch:\nGO: %s\nPY: %s", gCanon, pCanon)
		}
		for _, f := range []string{"candidate.json", "redactions.json", "REPRODUCE.md", "manifest.json"} {
			gb, err1 := os.ReadFile(filepath.Join(goPub, f))
			pb, err2 := os.ReadFile(filepath.Join(pyPub, f))
			if err1 != nil || err2 != nil || !bytes.Equal(gb, pb) {
				t.Errorf("%s mismatch (err1=%v err2=%v)", f, err1, err2)
			}
		}
	})

	t.Run("public_plan_parity", func(t *testing.T) {
		planOut := filepath.Join(tmp, "plan-out")
		gc, goOut, ge := runCLI(t, root, env, goBin, "public", "plan", "--run", goPub, "--config", fx["matching_config"], "--out", planOut)
		if gc != 0 || len(ge) != 0 {
			t.Fatalf("go plan: %d %q %s", gc, ge, goOut)
		}
		saved := map[string][]byte{}
		for _, rel := range []string{"reproduction.json", filepath.Join("frozen", "plan.json")} {
			b, err := os.ReadFile(filepath.Join(planOut, rel))
			if err != nil {
				t.Fatal(err)
			}
			saved[rel] = b
		}
		if err := os.RemoveAll(planOut); err != nil {
			t.Fatal(err)
		}
		pc, pyOut, pe := runPyInferyard(t, root, env, "public", "plan", "--run", goPub, "--config", fx["matching_config"], "--out", planOut)
		if pc != 0 || len(pe) != 0 {
			t.Fatalf("py plan: %d %q %s", pc, pe, pyOut)
		}
		if g, p := canonicalizeJSON(t, "go plan", goOut), canonicalizeJSON(t, "py plan", pyOut); g != p {
			t.Fatalf("plan stdout mismatch:\nGO: %s\nPY: %s", g, p)
		}
		for rel, gb := range saved {
			pb, err := os.ReadFile(filepath.Join(planOut, rel))
			if err != nil || !bytes.Equal(gb, pb) {
				t.Errorf("plan %s byte mismatch (err=%v)", rel, err)
			}
		}
	})

	t.Run("error_and_symlink_parity", func(t *testing.T) {
		gc, goOut, _ := runCLI(t, root, env, goBin, "public", "plan", "--run", goPub, "--config", fx["mismatch_config"], "--out", filepath.Join(tmp, "mm-go"))
		pc, pyOut, _ := runPyInferyard(t, root, env, "public", "plan", "--run", goPub, "--config", fx["mismatch_config"], "--out", filepath.Join(tmp, "mm-py"))
		if gc != 4 || pc != 4 || canonicalizeJSON(t, "go mm", goOut) != canonicalizeJSON(t, "py mm", pyOut) {
			t.Fatalf("mismatch: go=(%d,%s) py=(%d,%s)", gc, goOut, pc, pyOut)
		}
		existing := filepath.Join(tmp, "existing-empty")
		if err := os.MkdirAll(existing, 0o700); err != nil {
			t.Fatal(err)
		}
		gc, goOut, _ = runCLI(t, root, env, goBin, "public", "package", "--run", fx["sealed_run"], "--out", existing)
		pc, pyOut, _ = runPyInferyard(t, root, env, "public", "package", "--run", fx["sealed_run"], "--out", existing)
		if gc != 4 || pc != 4 || canonicalizeJSON(t, "go ex", goOut) != canonicalizeJSON(t, "py ex", pyOut) {
			t.Fatalf("existing: go=(%d,%s) py=(%d,%s)", gc, goOut, pc, pyOut)
		}
		if runtime.GOOS == "windows" {
			return
		}
		work := canonicalTempDir(t)
		group := filepath.Join(work, "group")
		if err := os.MkdirAll(filepath.Join(group, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("group", "sub"), filepath.Join(work, "cur")); err != nil {
			t.Fatal(err)
		}
		args := []string{"public", "plan", "--run", goPub, "--config", fx["matching_config"], "--out", "cur/../resolved-plan"}
		gc, goOut, ge := runCLI(t, work, env, goBin, args...)
		if gc != 0 {
			t.Fatalf("go symlink plan (%d): %s", gc, ge)
		}
		if err := os.RemoveAll(filepath.Join(group, "resolved-plan")); err != nil {
			t.Fatal(err)
		}
		exe, pyArgs := pythonExec(root, append([]string{"-B", "-m", "inferyard"}, args...)...)
		pc, pyOut, pe := runCLI(t, work, env, exe, pyArgs...)
		if pc != 0 {
			t.Fatalf("py symlink plan (%d): %s", pc, pe)
		}
		if g, p := canonicalizeJSON(t, "go sym", goOut), canonicalizeJSON(t, "py sym", pyOut); g != p {
			t.Errorf("symlink plan mismatch:\nGO: %s\nPY: %s", g, p)
		}
	})
}
