package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func w4bWriteCompareConfig(t *testing.T, dir, family, modelDir, tplPath, tplSHA, bundlePath, bundleVer string) string {
	t.Helper()
	rtDir := filepath.Join(dir, "rt-"+family)
	if err := os.MkdirAll(rtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(rtDir, "server")
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	exeID, err := config.HashFile(context.Background(), exePath, "")
	if err != nil {
		t.Fatal(err)
	}
	decl := map[string]any{
		"schema_version":    int64(3),
		"definition":        config.LocalInstallationDefinition,
		"family":            family,
		"executable":        exePath,
		"working_directory": dir,
		"runtime_roots":     []any{rtDir},
		"environment":       map[string]any{"PYTHONDONTWRITEBYTECODE": "1"},
	}
	rtDoc := map[string]any{
		"schema_version": int64(3),
		"definition":     config.LocalRuntimeDefinition,
		"installation":   decl,
		"python":         nil,
		"roots": []any{map[string]any{
			"path": exePath,
			"entries": []any{map[string]any{
				"path": filepath.Base(exePath), "sha256": exeID.SHA256,
				"size": exeID.Size, "symlink": nil,
			}},
		}},
		"unresolved_libraries": []any{},
	}
	rtRaw, err := canonicaljson.MarshalCompact(rtDoc)
	if err != nil {
		t.Fatal(err)
	}
	rtPath := filepath.Join(dir, "runtime-"+family+".json")
	if err := os.WriteFile(rtPath, rtRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	startup := []any{"--model", modelDir, "--host", "127.0.0.1", "--port", "8080"}
	if family == "omlx" {
		startup = []any{"serve", "--model-dir", filepath.Dir(modelDir), "--host", "127.0.0.1", "--port", "8080"}
	}
	cfg := map[string]any{
		"schema_version": int64(3),
		"definition":     "local-engine-config.v1",
		"device":         map[string]any{"id": "W4B-CMP-1", "client_position": "same_host_native"},
		"model": map[string]any{
			"display_name": "Local model", "repo": "local", "revision": "frozen",
			"kind": "directory", "local_path": modelDir, "packing": "4bit",
			"template_path": tplPath, "template_sha256": tplSHA,
		},
		"engine": map[string]any{
			"adapter": "local_openai_v1", "family": family, "backend": "metal",
			"installation_path": rtPath, "installation_sha256": evidence.SHA256Bytes(rtRaw),
			"startup_args": startup, "working_directory": dir, "served_model": filepath.Base(modelDir),
			"environment": map[string]any{"PYTHONDONTWRITEBYTECODE": "1"},
		},
		"endpoint":   map[string]any{"url": "http://127.0.0.1:8080", "server_pid": int64(12345), "process_start_ticks": int64(67890)},
		"bundle":     map[string]any{"path": bundlePath, "version": bundleVer},
		"generation": map[string]any{"temperature": int64(0), "max_tokens": int64(16)},
		"conditions": map[string]any{
			"context_size": int64(4096), "cache_policy": "unknown", "ac_online": true,
			"profile": "balanced", "governor": "unknown", "epp": "unknown",
			"model_loaded": true, "background_load": "idle",
		},
		"execution": map[string]any{"require_fresh_process": true, "warmup_count": int64(0)},
		"safety":    map[string]any{"interval_seconds": 0.5, "check_environment": true},
		"output":    map[string]any{"root": "results"},
	}
	rendered, err := config.RenderTOML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, family+".toml")
	if err := os.WriteFile(p, []byte(rendered), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func normalizeComparePlanDoc(t *testing.T, raw []byte, outDir string) string {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("invalid JSON: %v\nraw=%s", err, raw)
	}
	rootMap, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("expected JSON object: %s", raw)
	}
	normPlanObj := func(plan map[string]any) {
		sha, _ := plan["plan_sha256"].(string)
		if len(sha) != 64 {
			t.Fatalf("expected 64-char plan_sha256, got %q", sha)
		}
		plan["plan_sha256"] = "<PLAN_SHA>"
		if rbs, ok := plan["runtime_bindings"].([]any); ok {
			for _, item := range rbs {
				if rb, ok := item.(map[string]any); ok {
					rb["source_directory"] = "<TMP_SRC>"
				}
			}
		}
	}
	if det, ok := rootMap["details"].(map[string]any); ok {
		normPlanObj(det)
	} else if _, hasExp := rootMap["experiment"]; hasExp {
		normPlanObj(rootMap)
	}
	b, err := canonicaljson.MarshalCompact(rootMap)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	if outDir != "" {
		out = strings.ReplaceAll(out, outDir, "<OUT>")
	}
	return out
}

func TestW4bComparePlanParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})
	tmp := canonicalTempDir(t)

	// Trailing-space directory + symlink/.. traversal test.
	spaceDir := filepath.Join(tmp, "space dir ")
	modelDir := filepath.Join(spaceDir, "models", "demo-mlx")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "config.json"), []byte(`{"model_type":"qwen2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(spaceDir, "chat.jinja")
	if err := os.WriteFile(tplPath, []byte("{{ messages }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tplSHA := evidence.SHA256Bytes([]byte("{{ messages }}"))
	rawBnd, err := bundles.BundleBytes("zh-smoke")
	if err != nil {
		t.Fatal(err)
	}
	var bndMeta struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rawBnd, &bndMeta); err != nil || bndMeta.Version == "" {
		t.Fatalf("parse zh-smoke version: %v", err)
	}
	bndPath := filepath.Join(spaceDir, "zh-smoke.json")
	if err := os.WriteFile(bndPath, rawBnd, 0o600); err != nil {
		t.Fatal(err)
	}
	leftCfg := w4bWriteCompareConfig(t, spaceDir, "mlx-lm", modelDir, tplPath, tplSHA, bndPath, bndMeta.Version)
	rightCfg := w4bWriteCompareConfig(t, spaceDir, "omlx", modelDir, tplPath, tplSHA, bndPath, bndMeta.Version)

	dryArgs := []string{
		"compare-plan",
		"--left-config", leftCfg,
		"--right-config", rightCfg,
		"--bundle", bndPath,
		"--experiment-id", "w4b-cmp-exp",
		"--dry-run",
	}
	goDryCode, goDryOut, goDryErr := runCLI(t, root, env, goBin, dryArgs...)
	pyDryCode, pyDryOut, pyDryErr := runW2bPythonCLI(t, root, env, dryArgs...)
	if goDryCode != 0 || pyDryCode != 0 {
		t.Fatalf("compare-plan --dry-run failed: go=%d (%s) py=%d (%s)", goDryCode, goDryErr, pyDryCode, pyDryErr)
	}
	if normalizeComparePlanDoc(t, goDryOut, "") != normalizeComparePlanDoc(t, pyDryOut, "") {
		t.Fatalf("compare-plan --dry-run mismatch:\nGO: %s\nPY: %s", goDryOut, pyDryOut)
	}

	linkTarget := filepath.Join(tmp, "deep", "nest")
	if err := os.MkdirAll(linkTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	symLink := filepath.Join(tmp, "sym-link")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(linkTarget, symLink); err != nil {
			t.Fatal(err)
		}
	}
	goOut := filepath.Join(tmp, "deep", "go-plan ")
	pyOut := filepath.Join(tmp, "deep", "py-plan ")
	goOutArg, pyOutArg := goOut, pyOut
	if runtime.GOOS != "windows" {
		goOutArg = symLink + "/../go-plan "
		pyOutArg = symLink + "/../py-plan "
	}
	goCode, goStdout, goStderr := runCLI(t, root, env, goBin,
		"compare-plan", "--left-config", leftCfg, "--right-config", rightCfg, "--bundle", bndPath, "--out", goOutArg)
	pyCode, pyStdout, pyStderr := runW2bPythonCLI(t, root, env,
		"compare-plan", "--left-config", leftCfg, "--right-config", rightCfg, "--bundle", bndPath, "--out", pyOutArg)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("compare-plan --out failed: go=%d (%s) py=%d (%s)", goCode, goStderr, pyCode, pyStderr)
	}
	if normalizeComparePlanDoc(t, goStdout, goOut) != normalizeComparePlanDoc(t, pyStdout, pyOut) {
		t.Fatalf("compare-plan --out envelope mismatch:\nGO: %s\nPY: %s", goStdout, pyStdout)
	}
	goPlanRaw, err := os.ReadFile(filepath.Join(goOut, "plan.json"))
	if err != nil {
		t.Fatalf("read go plan.json in %q: %v", goOut, err)
	}
	pyPlanRaw, err := os.ReadFile(filepath.Join(pyOut, "plan.json"))
	if err != nil {
		t.Fatalf("read py plan.json in %q: %v", pyOut, err)
	}
	if normalizeComparePlanDoc(t, goPlanRaw, "") != normalizeComparePlanDoc(t, pyPlanRaw, "") {
		t.Fatalf("frozen plan.json mismatch:\nGO: %s\nPY: %s", goPlanRaw, pyPlanRaw)
	}
	assertW4aVerifyBoth(t, root, goBin, env, goOut, "validated")

	assertW3aParityMatch(t, root, goBin, env, []string{
		"compare-plan", "--left-config", leftCfg, "--right-config", rightCfg, "--bundle", bndPath, "--out", goOut,
	}, 2, true)
}
