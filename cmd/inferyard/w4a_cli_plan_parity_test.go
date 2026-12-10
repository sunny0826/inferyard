package main

import (
	"bytes"
	"io/fs"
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
	bndRaw, err := os.ReadFile(filepath.Join(root, "cli", "tests", "fixtures", "contracts", "bundle.valid.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), bndRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	tomlRaw, err := os.ReadFile(filepath.Join(root, "cli", "tests", "fixtures", "config", "valid.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfgText := strings.Replace(string(tomlRaw), `path = "../contracts/bundle.valid.json"`, `path = "bundle.json"`, 1)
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
		"schema_version": int64(3), "experiment_id": "exp-w4a-parity", "name": "W4a Plan Parity",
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
	loaded, err := config.LoadConfigWithBundle(filepath.Join(root, "cli", "tests", "fixtures", "config", "valid.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config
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

func w4aSnapshotTree(t *testing.T, dir string, remove bool) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, rErr := filepath.Rel(dir, p)
		if rErr != nil {
			return rErr
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		out[filepath.ToSlash(rel)] = raw
		return nil
	}); err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	if remove {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func w4aNormalizeCSPlanJSON(t *testing.T, label string, raw []byte) string {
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
	det["plan_sha256"] = "<PLAN_SHA>"
	exp["experiment_id"] = "<EXP_ID>"
	for _, tr := range det["trials"].([]any) {
		tr.(map[string]any)["trial_id"] = "<TRIAL_ID>"
	}
	out, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestW4aPlanCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	expPath := w4aWriteExperimentFixture(t, root, filepath.Join(tmp, "exp-src"), "experiment.json")
	assertW3aParityMatch(t, root, goBin, env, []string{"plan", "--experiment", expPath, "--dry-run"}, 0, true)

	outDir := filepath.Join(tmp, "frozen-exp")
	goCode, goOut, goErr := runCLI(t, root, env, goBin, "plan", "--experiment", expPath, "--out", outDir)
	if goCode != 0 {
		t.Fatalf("go plan freeze exit=%d stderr=%s stdout=%s", goCode, goErr, goOut)
	}
	goTree := w4aSnapshotTree(t, outDir, true)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, "plan", "--experiment", expPath, "--out", outDir)
	if pyCode != 0 {
		t.Fatalf("py plan freeze exit=%d stderr=%s stdout=%s", pyCode, pyErr, pyOut)
	}
	if string(goErr) != string(pyErr) || canonicalizeJSON(t, "go freeze", goOut) != canonicalizeJSON(t, "py freeze", pyOut) {
		t.Errorf("plan freeze output mismatch:\nGO: %s (%q)\nPY: %s (%q)", goOut, goErr, pyOut, pyErr)
	}
	pyTree := w4aSnapshotTree(t, outDir, false)
	if len(goTree) != len(pyTree) {
		t.Fatalf("frozen tree count go=%d py=%d", len(goTree), len(pyTree))
	}
	for rel, gBytes := range goTree {
		if !bytes.Equal(gBytes, pyTree[rel]) {
			t.Errorf("frozen file %s differs between Go and Python", rel)
		}
	}
	assertW3aParityMatch(t, root, goBin, env, []string{"plan", "--experiment", expPath, "--out", outDir}, 4, true)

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
			t.Fatalf("go symlink plan exit=%d stderr=%s stdout=%s", gCode, gErr, gOut)
		}
		gSymTree := w4aSnapshotTree(t, realOut, true)
		pCode, pOut, pErr := runW2bPythonCLI(t, root, env, symArgs...)
		if pCode != 0 {
			t.Fatalf("py symlink plan exit=%d stderr=%s stdout=%s", pCode, pErr, pOut)
		}
		if string(gErr) != string(pErr) || canonicalizeJSON(t, "go sym", gOut) != canonicalizeJSON(t, "py sym", pOut) {
			t.Errorf("symlink/space plan mismatch:\nGO: %s\nPY: %s", gOut, pOut)
		}
		pSymTree := w4aSnapshotTree(t, realOut, false)
		if !bytes.Equal(gSymTree["plan.json"], pSymTree["plan.json"]) {
			t.Errorf("symlink/space plan.json mismatch")
		}
	}

	csCfg := w4aWriteContextSpeedConfig(t, root, filepath.Join(tmp, "cs-ok"), 65536)
	gPreCode, gPreOut, gPreErr := runCLI(t, root, env, goBin, "plan", "--preset", "context-speed", "--config", csCfg, "--dry-run")
	pPreCode, pPreOut, pPreErr := runW2bPythonCLI(t, root, env, "plan", "--preset", "context-speed", "--config", csCfg, "--dry-run")
	if gPreCode != 0 || pPreCode != 0 || string(gPreErr) != string(pPreErr) {
		t.Fatalf("cs preview failed: go=%d(%q) py=%d(%q)", gPreCode, gPreErr, pPreCode, pPreErr)
	}
	if w4aNormalizeCSPlanJSON(t, "go cs preview", gPreOut) != w4aNormalizeCSPlanJSON(t, "py cs preview", pPreOut) {
		t.Errorf("cs preview normalized JSON mismatch:\nGO: %s\nPY: %s", gPreOut, pPreOut)
	}

	csOut := filepath.Join(tmp, "cs-frozen")
	gFrCode, gFrOut, gFrErr := runCLI(t, root, env, goBin, "plan", "--preset", "context-speed", "--config", csCfg, "--out", csOut)
	if gFrCode != 0 {
		t.Fatalf("go cs freeze exit=%d stderr=%s stdout=%s", gFrCode, gFrErr, gFrOut)
	}
	assertW4aVerifyBoth(t, root, goBin, env, csOut, "validated")
	if err := os.RemoveAll(csOut); err != nil {
		t.Fatal(err)
	}
	pFrCode, pFrOut, pFrErr := runW2bPythonCLI(t, root, env, "plan", "--preset", "context-speed", "--config", csCfg, "--out", csOut)
	if pFrCode != 0 || string(gFrErr) != string(pFrErr) {
		t.Fatalf("py cs freeze exit=%d stderr=%q", pFrCode, pFrErr)
	}
	if w4aNormalizeCSPlanJSON(t, "go cs freeze", gFrOut) != w4aNormalizeCSPlanJSON(t, "py cs freeze", pFrOut) {
		t.Errorf("cs freeze normalized JSON mismatch")
	}

	badCS := w4aWriteContextSpeedConfig(t, root, filepath.Join(tmp, "cs-bad"), 4096)
	assertW3aParityMatch(t, root, goBin, env, []string{"plan", "--preset", "context-speed", "--config", badCS, "--dry-run"}, 2, true)
}

func TestW4aContextSpeedSingleRunGuardParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	lockDir := filepath.Join(tmp, "locks")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": lockDir,
	})
	csCfg := w4aWriteContextSpeedConfig(t, root, filepath.Join(tmp, "cs-run-guard"), 65536)
	goCanon, _ := assertW3aParityMatch(t, root, goBin, env, []string{"run", "--config", csCfg}, 2, true)
	if !strings.Contains(goCanon, `"context_speed_requires_new_plan_and_batch"`) {
		t.Fatalf("expected context_speed_requires_new_plan_and_batch in %s", goCanon)
	}
}
