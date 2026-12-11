package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func buildPublicCLIFixtures(t *testing.T, root string) map[string]string {
	t.Helper()
	base := canonicalTempDir(t)
	rawCore, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatal(err)
	}
	parsedCore, err := canonicaljson.ParseStrict(rawCore)
	if err != nil {
		t.Fatal(err)
	}
	core := parsedCore.(map[string]any)
	bundle := cloneMapJSON(t, core)
	bundle["schema_version"] = int64(evidence.SchemaVersion)
	bundle["cases"] = []any{cloneAnyJSON(t, core["cases"].([]any)[0])}

	bpath := filepath.Join(base, "b.json")
	model := filepath.Join(base, "m.gguf")
	tmpl := filepath.Join(base, "t.jinja")
	mustWriteCanonicalJSON(t, bpath, bundle)
	_ = os.WriteFile(model, []byte("gguf"), 0o600)
	_ = os.WriteFile(tmpl, []byte("{{messages}}"), 0o600)

	lb := loadBaseFixtureConfig(t, root)
	cfg := cloneMapJSON(t, lb.Config)
	cfg["schema_version"] = int64(evidence.SchemaVersion)
	mdl := cfg["model"].(map[string]any)
	mdl["display_name"], mdl["local_path"], mdl["template_path"] = "pub-cli", model, tmpl
	cfg["engine"].(map[string]any)["startup_args"] = []any{"-m", model, "--chat-template-file", tmpl, "--host", "127.0.0.1", "--port", "8080"}
	cfg["bundle"] = map[string]any{"path": bpath, "version": bundle["version"]}
	cfg["generation"].(map[string]any)["seed_support"] = "supported"
	cond := cfg["conditions"].(map[string]any)
	cond["cache_policy"], cond["model_loaded"], cond["epp"] = "disabled", true, "e1"
	cfg["output"].(map[string]any)["root"] = filepath.Join(base, "runs")

	plan, err := config.CompileSinglePlan(cfg, bundle, "")
	if err != nil {
		t.Fatalf("CompileSinglePlan: %v", err)
	}
	j := openFixtureJournal(t, filepath.Join(base, "runs"), plan, 0, cfg, bundle, "r1", "single")
	envDoc := map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "k",
		"os_release": map[string]any{"ID": "f", "VERSION_ID": "1"},
		"cpu_flags": []any{"f"}, "scaling_driver": "d", "cpu_model": "C",
		"logical_cpus": int64(4), "memory_total_bytes": int64(16) << 30,
		"ac_online": true, "profile": "balanced", "governor": "powersave", "epp": "e1",
		"swap_pages": map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
	}
	_ = j.Observe("environment", "start", "", cloneMapJSON(t, envDoc))
	_ = j.Observe("environment", "end", "", cloneMapJSON(t, envDoc))
	_ = j.AppendEvent(map[string]any{
		"event_type": "run_stopped", "phase": "finalizing", "request_id": nil,
		"monotonic_ns": int64(1_000_000_000), "data": map[string]any{"reason": "user_cancelled"},
	})
	if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = j.Close()

	mc := filepath.Join(base, "ok.toml")
	xc := filepath.Join(base, "bad.toml")
	okTOML, err := config.RenderTOML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(mc, []byte(okTOML), 0o600)
	badCfg := cloneMapJSON(t, cfg)
	badCond := badCfg["conditions"].(map[string]any)
	threads, _ := jsonInt64(badCond["threads"])
	badCond["threads"] = threads + 1
	badTOML, err := config.RenderTOML(badCfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(xc, []byte(badTOML), 0o600)

	sealedDir, err := evidence.ResolvePath(j.Dir())
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"sealed_run":      sealedDir,
		"matching_config": mc,
		"mismatch_config": xc,
	}
}

func TestSafeReasonInvariantsAndFiltering(t *testing.T) {
	if len(safeReasons) < 900 {
		t.Fatalf("expected >=900 safeReasons entries, got %d", len(safeReasons))
	}
	for r := range safeReasons {
		if r == "" || strings.ContainsAny(r, " :\t\n") || r != strings.ToLower(r) {
			t.Errorf("invalid safeReasons entry %q", r)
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

func TestW1b2bPublicCLIBehaviorAndRoundTrips(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "INFERYARD_NO_DAEMON=1")

	fx := buildPublicCLIFixtures(t, root)
	tmp := canonicalTempDir(t)

	t.Run("help_and_invalid_args", func(t *testing.T) {
		for _, args := range [][]string{
			{"public", "--help"}, {"public", "-h"},
			{"public", "package", "--help"}, {"public", "package", "-h"}, {"public", "package", "--run", fx["sealed_run"], "--help"},
			{"public", "plan", "--help"}, {"public", "plan", "-h"}, {"public", "plan", "--run", fx["sealed_run"], "--config", fx["matching_config"], "--help"},
		} {
			gc, goOut, ge := runCLI(t, root, env, goBin, args...)
			if gc != 0 || len(goOut) == 0 || len(ge) != 0 {
				t.Errorf("%v: code=%d outLen=%d stderr=%q", args, gc, len(goOut), ge)
			}
		}
		for _, args := range [][]string{
			{"public"}, {"public", "unknown"}, {"public", "package"}, {"public", "package", "--run", fx["sealed_run"]},
			{"public", "package", "--", "--help"}, {"public", "plan"},
			{"public", "plan", "--run", fx["sealed_run"], "--out", filepath.Join(tmp, "unused")},
			{"public", "plan", "--", "--help"},
		} {
			gc, goOut, ge := runCLI(t, root, env, goBin, args...)
			var gd map[string]any
			if gc != 2 || len(ge) == 0 || json.Unmarshal(goOut, &gd) != nil {
				t.Fatalf("%v: code=%d stderr=%q out=%s", args, gc, ge, goOut)
			}
			if gd["status"] != "blocked" || gd["completeness"] != "incomplete" || !strings.Contains(string(goOut), `"invalid_input"`) {
				t.Errorf("%v unexpected envelope: %s", args, goOut)
			}
		}
	})

	goPub := filepath.Join(tmp, "pub-go")
	t.Run("public_package_and_verify", func(t *testing.T) {
		gc, goOut, ge := runCLI(t, root, env, goBin, "public", "package", "--run", fx["sealed_run"], "--out", goPub)
		if gc != 0 || len(ge) != 0 {
			t.Fatalf("public package: code=%d stderr=%q out=%s", gc, ge, goOut)
		}
		gCanon := canonicalizeJSON(t, "go pkg", goOut)
		if !strings.Contains(gCanon, `"command":"public package"`) || !strings.Contains(gCanon, `"evidence_dir":null`) {
			t.Fatalf("unexpected stdout: %s", gCanon)
		}
		for _, f := range []string{"candidate.json", "redactions.json", "REPRODUCE.md", "manifest.json"} {
			if raw, err := os.ReadFile(filepath.Join(goPub, f)); err != nil || len(raw) == 0 {
				t.Errorf("missing/empty %s: err=%v", f, err)
			}
		}
		if vc, vOut, vErr := runCLI(t, root, env, goBin, "verify", "--path", goPub); vc != 0 {
			t.Fatalf("verify public package failed (%d): %s\n%s", vc, vErr, vOut)
		}
	})

	t.Run("public_plan_and_verify", func(t *testing.T) {
		planOut := filepath.Join(tmp, "plan-out")
		gc, goOut, ge := runCLI(t, root, env, goBin, "public", "plan", "--run", goPub, "--config", fx["matching_config"], "--out", planOut)
		if gc != 0 || len(ge) != 0 {
			t.Fatalf("public plan: %d %q %s", gc, ge, goOut)
		}
		doc := decodeJSONMap(t, "public plan", goOut)
		if doc["command"] != "public plan" || doc["status"] != "planned" {
			t.Fatalf("unexpected public plan envelope: %s", goOut)
		}
		for _, rel := range []string{"reproduction.json", filepath.Join("frozen", "plan.json")} {
			if raw, err := os.ReadFile(filepath.Join(planOut, rel)); err != nil || len(raw) == 0 {
				t.Errorf("missing/empty plan %s: err=%v", rel, err)
			}
		}
		if vc, vOut, vErr := runCLI(t, root, env, goBin, "verify", "--path", filepath.Join(planOut, "frozen")); vc != 0 {
			t.Fatalf("verify public frozen plan failed (%d): %s\n%s", vc, vErr, vOut)
		}
	})

	t.Run("error_and_symlink_traversal", func(t *testing.T) {
		gc, goOut, _ := runCLI(t, root, env, goBin, "public", "plan", "--run", goPub, "--config", fx["mismatch_config"], "--out", filepath.Join(tmp, "mm-go"))
		if gc != 4 || !strings.Contains(string(goOut), `"public_local_configuration_mismatch"`) {
			t.Fatalf("mismatch: code=%d out=%s, want 4/public_local_configuration_mismatch", gc, goOut)
		}
		existing := filepath.Join(tmp, "existing-empty")
		if err := os.MkdirAll(existing, 0o700); err != nil {
			t.Fatal(err)
		}
		gc, goOut, _ = runCLI(t, root, env, goBin, "public", "package", "--run", fx["sealed_run"], "--out", existing)
		if gc != 4 || !strings.Contains(string(goOut), `"io_error"`) {
			t.Fatalf("existing: code=%d out=%s, want 4/io_error", gc, goOut)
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
		gc, goOut, ge := runCLI(t, work, env, goBin, "public", "plan", "--run", goPub, "--config", fx["matching_config"], "--out", "cur/../resolved-plan")
		if gc != 0 {
			t.Fatalf("symlink plan (%d): %s\n%s", gc, ge, goOut)
		}
		wantDir := filepath.Join(group, "resolved-plan")
		if _, err := os.Stat(filepath.Join(wantDir, "reproduction.json")); err != nil {
			t.Fatalf("expected symlink/.. plan under %q: %v", wantDir, err)
		}
	})
}
