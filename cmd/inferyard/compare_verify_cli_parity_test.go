package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertCLIParity(t *testing.T, root string, env []string, goBin, label string, wantCode int, args ...string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
	if goCode != wantCode || pyCode != wantCode {
		t.Fatalf("%s codes: go=%d (%q) py=%d (%q) want=%d", label, goCode, goErr, pyCode, pyErr, wantCode)
	}
	if g, p := canonicalizeJSON(t, "go "+label, goOut), canonicalizeJSON(t, "py "+label, pyOut); g != p {
		t.Errorf("%s mismatch:\nGO: %s\nPY: %s", label, g, p)
	}
}

func assertInvalidInputEnvelope(t *testing.T, root string, env []string, goBin, wantCmd string, args ...string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	pyCode, pyOut, _ := runPyInferyard(t, root, env, args...)
	if goCode != 2 || pyCode != 2 || len(goErr) == 0 {
		t.Fatalf("%v codes: go=%d py=%d stderr=%q", args, goCode, pyCode, goErr)
	}
	var gDoc, pDoc map[string]any
	if err := json.Unmarshal(goOut, &gDoc); err != nil {
		t.Fatalf("go json (%s): %v", goOut, err)
	}
	if err := json.Unmarshal(pyOut, &pDoc); err != nil {
		t.Fatalf("py json (%s): %v", pyOut, err)
	}
	if gDoc["command"] != wantCmd || gDoc["status"] != pDoc["status"] || gDoc["completeness"] != pDoc["completeness"] {
		t.Errorf("%v envelope mismatch: go=%v py=%v", args, gDoc, pDoc)
	}
	if !strings.Contains(string(goOut), `"invalid_input"`) || !strings.Contains(string(pyOut), `"invalid_input"`) {
		t.Errorf("%v missing invalid_input: go=%s py=%s", args, goOut, pyOut)
	}
}

func normalizeOutDir(raw []byte, outDir string) []byte {
	return []byte(strings.ReplaceAll(string(raw), outDir, "<OUT>"))
}

func assertWrittenCmdParity(t *testing.T, root string, env []string, goBin, label, goOutDir, pyOutDir string, files []string, goArgs, pyArgs []string) {
	t.Helper()
	gCode, gOut, gErr := runCLI(t, root, env, goBin, goArgs...)
	pCode, pOut, pErr := runPyInferyard(t, root, env, pyArgs...)
	if gCode != 0 || pCode != 0 {
		t.Fatalf("%s codes: go=%d (%q) py=%d (%q)", label, gCode, gErr, pCode, pErr)
	}
	gNorm := canonicalizeJSON(t, "go "+label, normalizeOutDir(gOut, goOutDir))
	pNorm := canonicalizeJSON(t, "py "+label, normalizeOutDir(pOut, pyOutDir))
	if gNorm != pNorm {
		t.Errorf("%s stdout mismatch:\nGO: %s\nPY: %s", label, gNorm, pNorm)
	}
	for _, f := range files {
		gb, err := os.ReadFile(filepath.Join(goOutDir, f))
		if err != nil {
			t.Fatalf("read go %s: %v", f, err)
		}
		pb, err := os.ReadFile(filepath.Join(pyOutDir, f))
		if err != nil {
			t.Fatalf("read py %s: %v", f, err)
		}
		if string(gb) != string(pb) {
			t.Errorf("%s file %s byte mismatch:\nGO: %s\nPY: %s", label, f, gb, pb)
		}
	}
}

func TestWave1b2bCompareAndVerifyCLICrossLanguageParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")
	fx := buildCompareVerifyFixtures(t, root, goBin, env)
	td := filepath.Join(root, "internal", "reporting", "testdata")
	fx["left"], fx["right"] = filepath.Join(fx["base"], "runs", "left"), filepath.Join(fx["base"], "runs", "right")
	copyDirFiles(t, filepath.Join(td, "sealed_run"), fx["left"])
	copyDirFiles(t, filepath.Join(td, "sealed_run_b"), fx["right"])
	for k, pair := range map[string][2]string{
		"spec":    {"spec.json", `{"version":1,"reference":"runs/left","candidates":["runs/right"],"constraints":[{"metric_id":"Q01","statistic":"rate","category":"qa","error_category":null,"source":"scoring","unit":"ratio","definition_version":"q01.v1","operator":">=","threshold":0.0}]}`},
		"bad_cfg": {"bad.toml", "[broken"},
		"leg_ok":  {"leg_ok/index.json", `{"report_format_version":2}`},
		"leg_bad": {"leg_bad/index.json", `{"report_format_version":"2"}`},
		"rep_bad": {"rep_bad/repetition-summary.json", `{"schema_version":999,"kind":"bad"}`},
		"ov_bad":  {"ov_bad/result.json", `{"protocol_sha256":"short","status":"evaluated","passed":true,"limitations":[]}`},
	} {
		p := filepath.Join(fx["base"], pair[0])
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(pair[1]), 0o600); err != nil {
			t.Fatal(err)
		}
		if k == "spec" || k == "bad_cfg" {
			fx[k] = p
		} else {
			fx[k] = filepath.Dir(p)
		}
	}
	outBase := canonicalTempDir(t)

	// 1. --help and bad flags on all 4 new commands
	t.Run("help_and_bad_flags", func(t *testing.T) {
		for _, cmd := range []string{"compare", "compare-engines", "repeat-summary", "filter-candidates"} {
			if code, out, stderr := runCLI(t, root, env, goBin, cmd, "--help"); code != 0 || len(out) == 0 {
				t.Errorf("%s --help -> code=%d stdout=%q stderr=%q", cmd, code, out, stderr)
			}
		}
		for _, tc := range []struct {
			cmd  string
			args []string
		}{
			{"compare", []string{"compare", "--left", fx["left"]}},
			{"compare", []string{"compare", "--left", fx["left"], "--right", fx["right"], "--out", filepath.Join(outBase, "x"), "--mode", "bogus"}},
			{"compare", []string{"compare", "--left", fx["left"], "--right", fx["right"], "--out", filepath.Join(outBase, "x"), "pos"}},
			{"compare-engines", []string{"compare-engines", "--plan", fx["ev2_p"]}},
			{"repeat-summary", []string{"repeat-summary", "--run", fx["rep_batch"]}},
			{"filter-candidates", []string{"filter-candidates", "--spec", fx["spec"]}},
		} {
			assertInvalidInputEnvelope(t, root, env, goBin, tc.cmd, tc.args...)
		}
		assertCLIParity(t, root, env, goBin, "compare_one_overhead", 4,
			"compare", "--left", fx["left"], "--right", fx["right"], "--out", filepath.Join(outBase, "one-ov"),
			"--left-overhead", fx["ov"],
		)
	})

	// 2. compare + verify comparison (+ --source-root + overlapping/malformed source-root errors)
	cmpGo, cmpPy := filepath.Join(outBase, "cmp-go"), filepath.Join(outBase, "cmp-py")
	t.Run("compare_and_verify_parity", func(t *testing.T) {
		assertWrittenCmdParity(t, root, env, goBin, "compare", cmpGo, cmpPy, []string{"comparison.json"},
			[]string{"compare", "--left", fx["left"], "--right", fx["right"], "--out", cmpGo, "--mode", "side-by-side"},
			[]string{"compare", "--left", fx["left"], "--right", fx["right"], "--out", cmpPy, "--mode", "side-by-side"},
		)
		assertCLIParity(t, root, env, goBin, "verify_cmp_go", 0, "verify", "--path", cmpGo)
		assertCLIParity(t, root, env, goBin, "verify_cmp_py", 0, "verify", "--path", cmpPy)

		movedRuns, oldRuns := filepath.Join(outBase, "moved_cmp_runs"), filepath.Dir(fx["left"])
		if err := os.Rename(oldRuns, movedRuns); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Rename(movedRuns, oldRuns) })
		assertCLIParity(t, root, env, goBin, "verify_cmp_source_root", 0,
			"verify", "--path", cmpGo, "--source-root", oldRuns+"="+movedRuns,
		)
		assertCLIParity(t, root, env, goBin, "verify_cmp_bad_root", 2,
			"verify", "--path", cmpGo, "--source-root", "malformed",
		)
		assertCLIParity(t, root, env, goBin, "verify_cmp_overlap_root", 2,
			"verify", "--path", cmpGo,
			"--source-root", oldRuns+"="+movedRuns,
			"--source-root", filepath.Join(oldRuns, "left")+"="+filepath.Join(movedRuns, "left"),
		)
		if err := os.Rename(movedRuns, oldRuns); err != nil {
			t.Fatal(err)
		}
	})

	// 3. compare-engines + verify engine-comparison (+ --source-root)
	engGo, engPy := filepath.Join(outBase, "eng-go"), filepath.Join(outBase, "eng-py")
	t.Run("compare_engines_and_verify_parity", func(t *testing.T) {
		assertWrittenCmdParity(t, root, env, goBin, "compare-engines", engGo, engPy, []string{"engine-comparison.json"},
			[]string{"compare-engines", "--plan", fx["ev2_p"], "--batch", fx["ev2_b"], "--out", engGo},
			[]string{"compare-engines", "--plan", fx["ev2_p"], "--batch", fx["ev2_b"], "--out", engPy},
		)
		assertCLIParity(t, root, env, goBin, "verify_eng_go", 0, "verify", "--path", engGo)
		assertCLIParity(t, root, env, goBin, "verify_eng_py", 0, "verify", "--path", engPy)

		movedEng := filepath.Join(outBase, "eng_v2_moved")
		if err := os.Rename(fx["ev2_d"], movedEng); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Rename(movedEng, fx["ev2_d"]) })
		assertCLIParity(t, root, env, goBin, "verify_eng_source_root", 0,
			"verify", "--path", engGo, "--source-root", fx["ev2_d"]+"="+movedEng,
		)
	})

	// 4. repeat-summary + verify repeat
	repGo, repPy := filepath.Join(outBase, "rep-go"), filepath.Join(outBase, "rep-py")
	t.Run("repeat_summary_and_verify_parity", func(t *testing.T) {
		files := []string{"repetition-summary.json", "plan.json", "analysis-0000.json"}
		assertWrittenCmdParity(t, root, env, goBin, "repeat-summary", repGo, repPy, files,
			[]string{"repeat-summary", "--run", fx["rep_batch"], "--out", repGo},
			[]string{"repeat-summary", "--run", fx["rep_batch"], "--out", repPy},
		)
		assertCLIParity(t, root, env, goBin, "verify_rep_go", 0, "verify", "--path", repGo)
		assertCLIParity(t, root, env, goBin, "verify_rep_py", 0, "verify", "--path", repPy)
		assertCLIParity(t, root, env, goBin, "verify_rep_bad", 4, "verify", "--path", fx["rep_bad"])
	})

	// 5. filter-candidates
	t.Run("filter_candidates_parity", func(t *testing.T) {
		fcGo, fcPy := filepath.Join(outBase, "fc-go"), filepath.Join(outBase, "fc-py")
		assertWrittenCmdParity(t, root, env, goBin, "filter-candidates", fcGo, fcPy, []string{"candidates.json"},
			[]string{"filter-candidates", "--spec", fx["spec"], "--out", fcGo},
			[]string{"filter-candidates", "--spec", fx["spec"], "--out", fcPy},
		)
	})

	// 6. verify across remaining artifact kinds & incompatible flags
	verifyCases := []struct {
		name string
		want int
		args []string
	}{
		{"public_verify_only", 0, []string{"verify", "--path", fx["pub_pkg"]}},
		{"public_source_run_only", 0, []string{"verify", "--path", fx["pub_pkg"], "--source-run", fx["pub_run"]}},
		{"public_config_match", 0, []string{"verify", "--path", fx["pub_pkg"], "--config", fx["pub_ok"]}},
		{"public_config_mismatch", 3, []string{"verify", "--path", fx["pub_pkg"], "--config", fx["pub_bad"]}},
		{"public_source_and_config_match", 0, []string{"verify", "--path", fx["pub_pkg"], "--source-run", fx["pub_run"], "--config", fx["pub_ok"]}},
		{"public_source_and_config_mismatch", 3, []string{"verify", "--path", fx["pub_pkg"], "--source-run", fx["pub_run"], "--config", fx["pub_bad"]}},
		{"ef_plan_file", 0, []string{"verify", "--path", fx["ef_pf"]}},
		{"ef_plan_dir", 0, []string{"verify", "--path", fx["ef_pd"]}},
		{"ef_sealed_v3", 0, []string{"verify", "--path", fx["ef_s"]}},
		{"ef_checkpoint", 3, []string{"verify", "--path", fx["ef_ck"]}},
		{"ef_legacy_v2", 2, []string{"verify", "--path", fx["ef_l"]}},
		{"overhead_plain", 0, []string{"verify", "--path", fx["ov"]}},
		{"overhead_not_passed", 3, []string{"verify", "--path", fx["ov_f"]}},
		{"overhead_target_run", 3, []string{"verify", "--path", fx["ov"], "--target-run", fx["ov_t"]}},
		{"overhead_target_run_missing_collector", 4, []string{"verify", "--path", fx["ov"], "--target-run", fx["left"]}},
		{"overhead_bad_marker", 4, []string{"verify", "--path", fx["ov_bad"]}},
		{"extension_closed", 0, []string{"verify", "--path", fx["ext"]}},
		{"legacy_report_v2", 2, []string{"verify", "--path", fx["leg_ok"]}},
		{"legacy_report_bad_ver", 4, []string{"verify", "--path", fx["leg_bad"]}},
		{"reject_target_run_on_run", 2, []string{"verify", "--path", fx["left"], "--target-run", fx["right"]}},
		{"reject_config_on_run", 2, []string{"verify", "--path", fx["left"], "--config", fx["pub_ok"]}},
		{"pre_dispatch_missing_config", 4, []string{"verify", "--path", fx["left"], "--config", filepath.Join(outBase, "no-such.toml")}},
		{"pre_dispatch_bad_toml_config", 2, []string{"verify", "--path", fx["left"], "--config", fx["bad_cfg"]}},
		{"reject_source_root_on_public", 2, []string{"verify", "--path", fx["pub_pkg"], "--source-root", "/old=/new"}},
	}
	for _, tc := range verifyCases {
		t.Run("verify_"+tc.name, func(t *testing.T) {
			assertCLIParity(t, root, env, goBin, tc.name, tc.want, tc.args...)
		})
	}
}
