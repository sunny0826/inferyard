package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var w4aSingleUUIDRe = regexp.MustCompile(`^single-[0-9a-f]{32}$`)

func w4aWriteExperimentFixture(t *testing.T, root, dir, expName string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bndRaw := []byte(fixtureValidBundleJSON)
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), bndRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	tomlRaw := readValidTOMLFixture(t, root)
	cfgText := strings.Replace(tomlRaw, `path = "../contracts/bundle.valid.json"`, `path = "bundle.json"`, 1)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	bdoc, err := bundles.ValidateBundleBytes(bndRaw)
	if err != nil {
		t.Fatal(err)
	}
	var caseIDs []any
	for _, rc := range bdoc["cases"].([]any) {
		caseIDs = append(caseIDs, rc.(map[string]any)["case_id"].(string))
	}
	exp := map[string]any{
		"schema_version": int64(3), "experiment_id": "exp-w4a-plan", "name": "W4a Plan Test",
		"definition_versions": map[string]any{"measurement": "phase2.v1", "scoring": "phase2.v3", "comparison": "phase2.v1"},
		"execution": map[string]any{
			"concurrency": int64(1), "automatic_retries": int64(0), "order": "seeded",
			"seed": int64(7), "service_transition": "operator_verified",
		},
		"comparison": map[string]any{"mode": "model", "factor": nil},
		"budget": map[string]any{
			"max_requests": int64(100), "max_wall_seconds": int64(50000),
			"min_disk_bytes": int64(1024), "min_available_memory_bytes": int64(1024),
		},
		"workloads": []any{map[string]any{
			"workload_id": "wl-main", "purpose": "quality",
			"config":                  map[string]any{"path": "config.toml", "sha256": evidence.SHA256Bytes([]byte(cfgText))},
			"bundle":                  map[string]any{"path": "bundle.json", "sha256": evidence.SHA256Bytes(bndRaw)},
			"protocol":                map[string]any{"kind": "fixed", "case_ids": caseIDs},
			"repeats":                 int64(2),
			"timeout_seconds":         int64(180),
			"overhead_budget_seconds": int64(10),
			"input_target_tokens":     nil,
			"output_budget_tokens":    int64(512),
		}},
	}
	expRaw, err := canonicaljson.MarshalCompact(exp)
	if err != nil {
		t.Fatal(err)
	}
	expPath := filepath.Join(dir, expName)
	if err := os.WriteFile(expPath, expRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	return expPath
}

func w4aWriteContextSpeedConfig(t *testing.T, root, dir string, ctxSize int64) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rawBundle, err := bundles.BundleBytes("zh-context-speed")
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(dir, "zh-context-speed.json")
	if err := os.WriteFile(bundlePath, rawBundle, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := loadBaseFixtureConfig(t, root)
	cfg := cloneMapJSON(t, loaded.Config)
	cfg["bundle"] = map[string]any{"path": bundlePath, "version": config.ContextSpeedBundleVersion}
	cfg["generation"] = config.ContextSpeedGeneration()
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
	rendered, err := config.RenderTOML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "speed.toml")
	if err := os.WriteFile(cfgPath, []byte(rendered), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func w4aValidateCSPlanJSON(t *testing.T, label string, raw []byte) {
	t.Helper()
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("%s invalid JSON: %v\n%s", label, err, raw)
	}
	doc := parsed.(map[string]any)
	det := doc["details"].(map[string]any)
	exp := det["experiment"].(map[string]any)
	expID, _ := exp["experiment_id"].(string)
	if !w4aSingleUUIDRe.MatchString(expID) {
		t.Fatalf("%s unexpected experiment_id %q", label, expID)
	}
	if hash, err := config.PlanHash(det); err != nil || hash != det["plan_sha256"] {
		t.Fatalf("%s invalid plan_sha256: got=%v want=%s err=%v", label, det["plan_sha256"], hash, err)
	}
}

func TestW4aPlanCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	expPath := w4aWriteExperimentFixture(t, root, filepath.Join(tmp, "exp-src"), "experiment.json")
	dryCode, dryOut, dryErr := runCLI(t, root, env, goBin, "plan", "--experiment", expPath, "--dry-run")
	if dryCode != 0 || len(dryErr) != 0 {
		t.Fatalf("plan --dry-run exit=%d stderr=%q stdout=%s", dryCode, dryErr, dryOut)
	}
	dryParsed, err := canonicaljson.ParseStrict(dryOut)
	if err != nil {
		t.Fatalf("dry-run invalid JSON: %v", err)
	}
	dryDet := dryParsed.(map[string]any)["details"].(map[string]any)
	if hash, err := config.PlanHash(dryDet); err != nil || hash != dryDet["plan_sha256"] {
		t.Fatalf("dry-run plan_sha256 mismatch: got=%v want=%s err=%v", dryDet["plan_sha256"], hash, err)
	}

	outDir := filepath.Join(tmp, "frozen-exp")
	goCode, goOut, goErr := runCLI(t, root, env, goBin, "plan", "--experiment", expPath, "--out", outDir)
	if goCode != 0 {
		t.Fatalf("plan freeze exit=%d stderr=%s stdout=%s", goCode, goErr, goOut)
	}
	assertW4aVerify(t, root, goBin, env, outDir, "validated")
	assertGoCLIExpect(t, root, goBin, env, []string{"plan", "--experiment", expPath, "--out", outDir}, 4, true)

	if runtime.GOOS != "windows" {
		symParent := filepath.Join(tmp, "sym-parent")
		symSub := filepath.Join(symParent, "sub")
		if err := os.MkdirAll(symSub, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = w4aWriteExperimentFixture(t, root, symParent, "exp space .json")
		link := filepath.Join(tmp, "link-sub")
		if err := os.Symlink(symSub, link); err != nil {
			t.Fatal(err)
		}
		realOut := filepath.Join(symParent, "plan out ")
		symArgs := []string{"plan", "--experiment", link + "/../exp space .json", "--out", link + "/../plan out "}
		gCode, gOut, gErr := runCLI(t, root, env, goBin, symArgs...)
		if gCode != 0 {
			t.Fatalf("symlink plan exit=%d stderr=%s stdout=%s", gCode, gErr, gOut)
		}
		if _, err := os.Stat(filepath.Join(realOut, "plan.json")); err != nil {
			t.Fatalf("expected plan.json under %q: %v", realOut, err)
		}
		assertW4aVerify(t, root, goBin, env, realOut, "validated")
	}

	csCfg := w4aWriteContextSpeedConfig(t, root, filepath.Join(tmp, "cs-ok"), 65536)
	gPreCode, gPreOut, gPreErr := runCLI(t, root, env, goBin, "plan", "--preset", "context-speed", "--config", csCfg, "--dry-run")
	if gPreCode != 0 || len(gPreErr) != 0 {
		t.Fatalf("cs preview failed: code=%d stderr=%q", gPreCode, gPreErr)
	}
	w4aValidateCSPlanJSON(t, "cs preview", gPreOut)

	csOut := filepath.Join(tmp, "cs-frozen")
	gFrCode, gFrOut, gFrErr := runCLI(t, root, env, goBin, "plan", "--preset", "context-speed", "--config", csCfg, "--out", csOut)
	if gFrCode != 0 || len(gFrErr) != 0 {
		t.Fatalf("cs freeze exit=%d stderr=%q stdout=%s", gFrCode, gFrErr, gFrOut)
	}
	w4aValidateCSPlanJSON(t, "cs freeze", gFrOut)
	assertW4aVerify(t, root, goBin, env, csOut, "validated")

	badCS := w4aWriteContextSpeedConfig(t, root, filepath.Join(tmp, "cs-bad"), 4096)
	assertGoCLIExpect(t, root, goBin, env, []string{"plan", "--preset", "context-speed", "--config", badCS, "--dry-run"}, 2, true)
}

func TestW4aContextSpeedSingleRunGuard(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	lockDir := filepath.Join(tmp, "locks")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": lockDir,
	})
	csCfg := w4aWriteContextSpeedConfig(t, root, filepath.Join(tmp, "cs-run-guard"), 65536)
	goCanon, _ := assertGoCLIExpect(t, root, goBin, env, []string{"run", "--config", csCfg}, 2, true)
	if !strings.Contains(goCanon, `"context_speed_requires_new_plan_and_batch"`) {
		t.Fatalf("expected context_speed_requires_new_plan_and_batch in %s", goCanon)
	}
}
