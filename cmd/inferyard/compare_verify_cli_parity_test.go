package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertGoCLIStatus(t *testing.T, root string, env []string, goBin, label string, wantCode int, wantStatus, wantSub string, args ...string) map[string]any {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	if goCode != wantCode {
		t.Fatalf("%s exit=%d want %d (stderr=%q out=%s)", label, goCode, wantCode, goErr, goOut)
	}
	canon := canonicalizeJSON(t, label, goOut)
	doc := decodeJSONMap(t, label, goOut)
	if wantStatus != "" && doc["status"] != wantStatus {
		t.Errorf("%s status=%v want %q\nraw=%s", label, doc["status"], wantStatus, canon)
	}
	if wantSub != "" && !strings.Contains(canon, wantSub) {
		t.Errorf("%s missing %q in %s", label, wantSub, canon)
	}
	return doc
}

func assertInvalidInputEnvelope(t *testing.T, root string, env []string, goBin, wantCmd string, args ...string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	if goCode != 2 || len(goErr) == 0 {
		t.Fatalf("%v code=%d stderr=%q, want 2 with stderr", args, goCode, goErr)
	}
	var gDoc map[string]any
	if err := json.Unmarshal(goOut, &gDoc); err != nil {
		t.Fatalf("go json (%s): %v", goOut, err)
	}
	if gDoc["command"] != wantCmd || gDoc["status"] != "blocked" || gDoc["completeness"] != "incomplete" || !strings.Contains(string(goOut), `"invalid_input"`) {
		t.Errorf("%v unexpected envelope: %s", args, goOut)
	}
}

func assertWrittenCmdOutput(t *testing.T, root string, env []string, goBin, label, outDir, wantCmd string, files []string, args []string) map[string]any {
	t.Helper()
	gCode, gOut, gErr := runCLI(t, root, env, goBin, args...)
	if gCode != 0 {
		t.Fatalf("%s exit=%d stderr=%q out=%s", label, gCode, gErr, gOut)
	}
	_ = canonicalizeJSON(t, label, gOut)
	doc := decodeJSONMap(t, label, gOut)
	if doc["command"] != wantCmd {
		t.Errorf("%s command=%v want %q", label, doc["command"], wantCmd)
	}
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(outDir, f))
		if err != nil || len(raw) == 0 {
			t.Fatalf("%s missing/empty %s: err=%v", label, f, err)
		}
		_ = canonicalizeJSON(t, label+"/"+f, raw)
	}
	return doc
}

func TestWave1b2bCompareAndVerifyCLIBehavior(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "INFERYARD_NO_DAEMON=1")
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

	// 1. --help and bad flags on all 4 commands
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
		assertGoCLIStatus(t, root, env, goBin, "compare_one_overhead", 4, "error", "",
			"compare", "--left", fx["left"], "--right", fx["right"], "--out", filepath.Join(outBase, "one-ov"),
			"--left-overhead", fx["ov"],
		)
	})

	// 2. compare + verify comparison (+ --source-root + overlapping/malformed source-root errors)
	cmpGo := filepath.Join(outBase, "cmp-go")
	t.Run("compare_and_verify", func(t *testing.T) {
		assertWrittenCmdOutput(t, root, env, goBin, "compare", cmpGo, "compare", []string{"comparison.json"},
			[]string{"compare", "--left", fx["left"], "--right", fx["right"], "--out", cmpGo, "--mode", "side-by-side"},
		)
		assertGoCLIStatus(t, root, env, goBin, "verify_cmp", 0, "verified", "", "verify", "--path", cmpGo)

		movedRuns, oldRuns := filepath.Join(outBase, "moved_cmp_runs"), filepath.Dir(fx["left"])
		if err := os.Rename(oldRuns, movedRuns); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Rename(movedRuns, oldRuns) })
		assertGoCLIStatus(t, root, env, goBin, "verify_cmp_source_root", 0, "verified", "",
			"verify", "--path", cmpGo, "--source-root", oldRuns+"="+movedRuns,
		)
		assertGoCLIStatus(t, root, env, goBin, "verify_cmp_bad_root", 2, "blocked", `"invalid_input"`,
			"verify", "--path", cmpGo, "--source-root", "malformed",
		)
		assertGoCLIStatus(t, root, env, goBin, "verify_cmp_overlap_root", 2, "blocked", `"invalid_input"`,
			"verify", "--path", cmpGo,
			"--source-root", oldRuns+"="+movedRuns,
			"--source-root", filepath.Join(oldRuns, "left")+"="+filepath.Join(movedRuns, "left"),
		)
		if err := os.Rename(movedRuns, oldRuns); err != nil {
			t.Fatal(err)
		}
	})

	// 3. compare-engines + verify engine-comparison (+ --source-root)
	engGo := filepath.Join(outBase, "eng-go")
	t.Run("compare_engines_and_verify", func(t *testing.T) {
		assertWrittenCmdOutput(t, root, env, goBin, "compare-engines", engGo, "compare-engines", []string{"engine-comparison.json"},
			[]string{"compare-engines", "--plan", fx["ev2_p"], "--batch", fx["ev2_b"], "--out", engGo},
		)
		assertGoCLIStatus(t, root, env, goBin, "verify_eng", 0, "verified", "", "verify", "--path", engGo)

		movedEng := filepath.Join(outBase, "eng_v2_moved")
		if err := os.Rename(fx["ev2_d"], movedEng); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Rename(movedEng, fx["ev2_d"]) })
		assertGoCLIStatus(t, root, env, goBin, "verify_eng_source_root", 0, "verified", "",
			"verify", "--path", engGo, "--source-root", fx["ev2_d"]+"="+movedEng,
		)
	})

	// 4. repeat-summary + verify repeat
	repGo := filepath.Join(outBase, "rep-go")
	t.Run("repeat_summary_and_verify", func(t *testing.T) {
		files := []string{"repetition-summary.json", "plan.json", "analysis-0000.json"}
		assertWrittenCmdOutput(t, root, env, goBin, "repeat-summary", repGo, "repeat-summary", files,
			[]string{"repeat-summary", "--run", fx["rep_batch"], "--out", repGo},
		)
		assertGoCLIStatus(t, root, env, goBin, "verify_rep", 0, "verified", "", "verify", "--path", repGo)
		assertGoCLIStatus(t, root, env, goBin, "verify_rep_bad", 4, "error", "", "verify", "--path", fx["rep_bad"])
	})

	// 5. filter-candidates
	t.Run("filter_candidates", func(t *testing.T) {
		fcGo := filepath.Join(outBase, "fc-go")
		assertWrittenCmdOutput(t, root, env, goBin, "filter-candidates", fcGo, "filter-candidates", []string{"candidates.json"},
			[]string{"filter-candidates", "--spec", fx["spec"], "--out", fcGo},
		)
	})

	// 6. verify across remaining artifact kinds & incompatible flags
	verifyCases := []struct {
		name       string
		wantCode   int
		wantStatus string
		args       []string
	}{
		{"public_verify_only", 0, "verified", []string{"verify", "--path", fx["pub_pkg"]}},
		{"public_source_run_only", 0, "verified", []string{"verify", "--path", fx["pub_pkg"], "--source-run", fx["pub_run"]}},
		{"public_config_match", 0, "matched", []string{"verify", "--path", fx["pub_pkg"], "--config", fx["pub_ok"]}},
		{"public_config_mismatch", 3, "mismatch", []string{"verify", "--path", fx["pub_pkg"], "--config", fx["pub_bad"]}},
		{"public_source_and_config_match", 0, "matched", []string{"verify", "--path", fx["pub_pkg"], "--source-run", fx["pub_run"], "--config", fx["pub_ok"]}},
		{"public_source_and_config_mismatch", 3, "mismatch", []string{"verify", "--path", fx["pub_pkg"], "--source-run", fx["pub_run"], "--config", fx["pub_bad"]}},
		{"ef_plan_file", 0, "validated", []string{"verify", "--path", fx["ef_pf"]}},
		{"ef_plan_dir", 0, "validated", []string{"verify", "--path", fx["ef_pd"]}},
		{"ef_sealed_v3", 0, "verified", []string{"verify", "--path", fx["ef_s"]}},
		{"ef_checkpoint", 3, "partial", []string{"verify", "--path", fx["ef_ck"]}},
		{"ef_legacy_v2", 2, "blocked", []string{"verify", "--path", fx["ef_l"]}},
		{"overhead_plain", 0, "passed", []string{"verify", "--path", fx["ov"]}},
		{"overhead_not_passed", 3, "not_passed", []string{"verify", "--path", fx["ov_f"]}},
		{"overhead_target_run", 3, "not_passed", []string{"verify", "--path", fx["ov"], "--target-run", fx["ov_t"]}},
		{"overhead_target_run_missing_collector", 4, "error", []string{"verify", "--path", fx["ov"], "--target-run", fx["left"]}},
		{"overhead_bad_marker", 4, "error", []string{"verify", "--path", fx["ov_bad"]}},
		{"extension_closed", 0, "verified", []string{"verify", "--path", fx["ext"]}},
		{"legacy_report_v2", 2, "blocked", []string{"verify", "--path", fx["leg_ok"]}},
		{"legacy_report_bad_ver", 4, "error", []string{"verify", "--path", fx["leg_bad"]}},
		{"reject_target_run_on_run", 2, "blocked", []string{"verify", "--path", fx["left"], "--target-run", fx["right"]}},
		{"reject_config_on_run", 2, "blocked", []string{"verify", "--path", fx["left"], "--config", fx["pub_ok"]}},
		{"pre_dispatch_missing_config", 4, "error", []string{"verify", "--path", fx["left"], "--config", filepath.Join(outBase, "no-such.toml")}},
		{"pre_dispatch_bad_toml_config", 2, "blocked", []string{"verify", "--path", fx["left"], "--config", fx["bad_cfg"]}},
		{"reject_source_root_on_public", 2, "blocked", []string{"verify", "--path", fx["pub_pkg"], "--source-root", "/old=/new"}},
	}
	for _, tc := range verifyCases {
		t.Run("verify_"+tc.name, func(t *testing.T) {
			assertGoCLIStatus(t, root, env, goBin, tc.name, tc.wantCode, tc.wantStatus, "", tc.args...)
		})
	}
}
