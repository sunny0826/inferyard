package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func assertGoCLIExpect(
	t *testing.T, root, goBin string, env []string, args []string, wantCode int, requireStderr bool,
) (string, string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	if goCode != wantCode {
		t.Fatalf("%v exit=%d (stderr=%q out=%s), want %d", args, goCode, goErr, goOut, wantCode)
	}
	goCanon := canonicalizeJSON(t, "go "+strings.Join(args, " "), goOut)
	if requireStderr && strings.TrimSpace(string(goErr)) == "" {
		t.Errorf("%v expected non-empty stderr", args)
	}
	return goCanon, string(goErr)
}

func normalizeInitEnvelope(t *testing.T, label string, raw []byte, outPath string) string {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("%s invalid JSON: %v\nraw=%s", label, err, raw)
	}
	b, err := canonicaljson.MarshalCompact(val)
	if err != nil {
		t.Fatalf("%s marshal: %v", label, err)
	}
	return strings.ReplaceAll(string(b), outPath, "<OUT>")
}

func TestW3aMissingSubcommandsAndHelp(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	badCases := [][]string{
		{"init"},
		{"init", "--", "--help"},
		{"init", "--out", "/tmp/w3a-extra", "extra"},
		{"config"},
		{"config", "unknown"},
		{"config", "assets"},
		{"config", "assets", "--", "--help"},
		{"config", "assets", "--model", "a", "--engine", "b", "--out", "c", "extra"},
		{"model"},
		{"model", "unknown"},
		{"model", "resolve"},
		{"model", "resolve", "--", "--help"},
		{"model", "resolve", "--source", "https://huggingface.co/a/b/blob/main/x.gguf", "--kind", "bad"},
		{"model", "acquire"},
		{"model", "acquire", "--source", "x", "--out", "y", "--mirror", "bad"},
		{"model", "acquire", "--source", "x", "--out", "y", "--resume=false"},
		{"model", "acquire", "--source", "x", "--out", "y", "--progress-stream=false"},
		{"model", "acquire-polystrata"},
		{"model", "acquire-polystrata", "--installation", "a", "--family", "qwen", "--model", "9b", "--backend", "bad"},
		{"model", "acquire-polystrata", "--installation", "a", "--family", "qwen", "--model", "9b", "--progress-stream=false"},
		{"runtime"},
		{"runtime", "unknown"},
		{"runtime", "prepare"},
		{"runtime", "prepare", "--", "--help"},
		{"engine"},
		{"engine", "acquire"},
		{"engine", "acquire", "--source", "x", "--out", "y", "--resume=false"},
		{"engine", "prepare"},
		{"engine", "prepare", "--source", "x", "--out", "y", "--progress-stream=false"},
		{"engine", "prepare-venv"},
		{"engine", "prepare-venv", "--family", "bad", "--out", "x"},
		{"engine", "prepare-venv", "--family", "mlx-lm", "--out", "x", "--upgrade=false"},
		{"engine", "prepare-strata"},
		{"engine", "prepare-strata", "--out", "x", "--skip-engine=false"},
		{"engine", "prepare-polystrata"},
		{"engine", "prepare-polystrata", "--out", "x", "--engine-only=false"},
		{"engine", "prepare-polystrata", "--out", "x", "--backend", "bad"},
	}
	for _, args := range badCases {
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		if goCode != 2 {
			t.Errorf("%v exit=%d (%s), want 2", args, goCode, goErr)
			continue
		}
		var doc struct {
			Status       string   `json:"status"`
			Completeness string   `json:"completeness"`
			Limitations  []string `json:"limitations"`
		}
		if err := json.Unmarshal(goOut, &doc); err != nil {
			t.Errorf("%v invalid Go JSON: %v\n%s", args, err, goOut)
			continue
		}
		if doc.Status != "blocked" || doc.Completeness != "incomplete" || len(doc.Limitations) != 1 || doc.Limitations[0] != "invalid_input" {
			t.Errorf("%v unexpected Go envelope: %s", args, goOut)
		}
	}

	helpCases := [][]string{
		{"init", "-h"},
		{"init", "--help"},
		{"init", "--out", "foo", "--help"},
		{"config", "-h"},
		{"config", "--help"},
		{"config", "assets", "--help"},
		{"model", "-h"},
		{"model", "--help"},
		{"model", "resolve", "-h"},
		{"model", "acquire", "--help"},
		{"model", "acquire-polystrata", "--help"},
		{"runtime", "-h"},
		{"runtime", "--help"},
		{"runtime", "prepare", "--help"},
		{"engine", "--help"},
		{"engine", "acquire", "--help"},
		{"engine", "prepare", "--help"},
		{"engine", "prepare-venv", "--help"},
		{"engine", "prepare-strata", "--help"},
		{"engine", "prepare-polystrata", "--help"},
	}
	for _, args := range helpCases {
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		if goCode != 0 {
			t.Errorf("%v help exit=%d (%s), want 0", args, goCode, goErr)
		}
		if strings.TrimSpace(string(goOut)) == "" {
			t.Errorf("%v expected non-empty help stdout", args)
		}
	}
}

func TestW3aInitConfigAssetsAndRuntimeCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	// 1. init with trailing space in output directory (POSIX) + explicit --bundle.
	goDir := filepath.Join(tmp, "ws-go ")
	if runtime.GOOS == "windows" {
		goDir = filepath.Join(tmp, "ws-go")
	}
	gCode, gOut, gErr := runCLI(t, root, env, goBin, "init", "--out", goDir, "--bundle", "zh-smoke")
	if gCode != 0 {
		t.Fatalf("init exit=%d (%s) out=%s", gCode, gErr, gOut)
	}
	initDoc := decodeJSONMap(t, "init", gOut)
	if initDoc["command"] != "init" || initDoc["status"] != "prepared" {
		t.Fatalf("unexpected init envelope: %s", gOut)
	}
	goPrep, err := os.ReadFile(filepath.Join(goDir, "preparation.json"))
	if err != nil {
		t.Fatalf("read preparation.json: %v", err)
	}
	prepDoc := decodeJSONMap(t, "preparation.json", goPrep)
	if prepDoc["bundle"] != "zh-smoke" {
		t.Errorf("unexpected preparation.json bundle: %+v", prepDoc)
	}
	if _, err := os.Stat(filepath.Join(goDir, "bundles", "zh-smoke.json")); err != nil {
		t.Errorf("expected zh-smoke.json bundle copied: %v", err)
	}

	// 2. init on existing directory -> exit 2 output_exists.
	dupCanon, _ := assertGoCLIExpect(t, root, goBin, env, []string{"init", "--out", goDir}, 2, true)
	if !strings.Contains(dupCanon, `"output_exists"`) {
		t.Errorf("expected output_exists limitation: %s", dupCanon)
	}

	// 3. init preserves symlink/.. traversal on POSIX.
	if runtime.GOOS != "windows" {
		realParent := filepath.Join(tmp, "real-parent")
		realSub := filepath.Join(realParent, "sub")
		if err := os.MkdirAll(realSub, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(tmp, "link-sub")
		if err := os.Symlink(realSub, link); err != nil {
			t.Fatal(err)
		}
		symGo := link + "/../sym-go"
		gc, goS, ge := runCLI(t, root, env, goBin, "init", "--out", symGo, "--bundle", "zh-smoke")
		if gc != 0 {
			t.Fatalf("init symlink/.. exit=%d (%s) out=%s", gc, ge, goS)
		}
		wantGo := filepath.Join(realParent, "sym-go")
		if _, err := os.Stat(filepath.Join(wantGo, "preparation.json")); err != nil {
			t.Errorf("expected symlink/.. output at %q: %v", wantGo, err)
		}
		if _, err := os.Stat(filepath.Join(tmp, "sym-go")); !os.IsNotExist(err) {
			t.Errorf("must not create collapsed path %q", filepath.Join(tmp, "sym-go"))
		}
	}

	// 4. config assets & runtime prepare error/platform checks.
	dummyModel := filepath.Join(tmp, "m.gguf")
	dummyEngine := filepath.Join(tmp, "llama-server")
	_ = os.WriteFile(dummyModel, []byte("not-gguf"), 0o600)
	_ = os.WriteFile(dummyEngine, []byte("#!/bin/sh\n"), 0o755)
	assertGoCLIExpect(t, root, goBin, env, []string{
		"config", "assets", "--model", dummyModel, "--engine", dummyEngine, "--out", filepath.Join(tmp, "assets-out"),
	}, 2, true)
	assertGoCLIExpect(t, root, goBin, env, []string{
		"runtime", "prepare", "--profile", "prism-b10743-adfffbe-win-cpu-x64",
		"--archive", dummyModel, "--out", filepath.Join(tmp, "rt-out"),
	}, 2, true)
}

func TestW3aModelCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	// 1. model resolve error envelopes & stderr formatting.
	resolveCases := [][]string{
		{"model", "resolve", "--source", "https://evil.example/a/b/blob/main/x.gguf"},
		{"model", "resolve", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--timeout-seconds", "0"},
		{"model", "resolve", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--timeout-seconds", "-5"},
		{"model", "resolve", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--proxy-origin", ""},
		{"model", "resolve", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--token-env", ""},
		{"model", "resolve", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--token-env", "NONEXISTENT_W3A_TOKEN_ENV_999"},
	}
	for _, args := range resolveCases {
		canon, _ := assertGoCLIExpect(t, root, goBin, env, args, 2, true)
		if !strings.Contains(canon, `"status":"blocked"`) {
			t.Errorf("%v expected blocked: %s", args, canon)
		}
	}

	// 2. model acquire: RequirePinned=true rejects unpinned URLs and invalid flags.
	outDir := filepath.Join(tmp, "model-out")
	acquireCases := [][]string{
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--out", outDir},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--timeout-seconds", "0"},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--proxy-origin", ""},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--token-env", ""},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--token-env", "NONEXISTENT_W3A_TOKEN_ENV_999"},
	}
	for _, args := range acquireCases {
		canon, _ := assertGoCLIExpect(t, root, goBin, env, args, 2, true)
		if !strings.Contains(canon, `"status":"blocked"`) {
			t.Errorf("%v expected blocked: %s", args, canon)
		}
	}

	// 3. model acquire-polystrata error envelopes.
	missingInst := filepath.Join(tmp, "missing-installation.json")
	psCases := [][]string{
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b"},
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b", "--timeout-seconds", "0"},
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b", "--proxy-origin", ""},
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b", "--context", "0"},
	}
	for _, args := range psCases {
		canon, _ := assertGoCLIExpect(t, root, goBin, env, args, 2, true)
		if !strings.Contains(canon, `"status":"blocked"`) {
			t.Errorf("%v expected blocked: %s", args, canon)
		}
	}
}
