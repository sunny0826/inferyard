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

func assertW3aParityMatch(
	t *testing.T, root, goBin string, env []string, args []string, wantCode int, checkStderr bool,
) (string, string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, args...)
	if goCode != wantCode || pyCode != wantCode {
		t.Fatalf("%v exit codes: go=%d (stderr=%q) py=%d (stderr=%q), want %d", args, goCode, goErr, pyCode, pyErr, wantCode)
	}
	goCanon := canonicalizeJSON(t, "go "+strings.Join(args, " "), goOut)
	pyCanon := canonicalizeJSON(t, "py "+strings.Join(args, " "), pyOut)
	if goCanon != pyCanon {
		t.Errorf("%v canonical JSON mismatch:\nGO: %s\nPY: %s", args, goCanon, pyCanon)
	}
	if checkStderr && string(goErr) != string(pyErr) {
		t.Errorf("%v stderr mismatch:\nGO: %q\nPY: %q", args, string(goErr), string(pyErr))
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

func TestW3aMissingSubcommandsAndHelpParity(t *testing.T) {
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
		pyCode, _, pyErr := runW2bPythonCLI(t, root, env, args...)
		if goCode != 2 || pyCode != 2 {
			t.Errorf("%v codes: go=%d (%s) py=%d (%s), want 2", args, goCode, goErr, pyCode, pyErr)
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
		pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, args...)
		if goCode != 0 || pyCode != 0 {
			t.Errorf("%v help codes: go=%d (%s) py=%d (%s), want 0", args, goCode, goErr, pyCode, pyErr)
		}
		if strings.TrimSpace(string(goOut)) == "" || strings.TrimSpace(string(pyOut)) == "" {
			t.Errorf("%v expected non-empty help stdout: go=%q py=%q", args, goOut, pyOut)
		}
	}
}

func TestW3aInitConfigAssetsAndRuntimeCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	// 1. init with trailing space in output directory (POSIX) + explicit --bundle.
	goDir := filepath.Join(tmp, "ws-go ")
	pyDir := filepath.Join(tmp, "ws-py ")
	if runtime.GOOS == "windows" {
		goDir = filepath.Join(tmp, "ws-go")
		pyDir = filepath.Join(tmp, "ws-py")
	}
	gCode, gOut, gErr := runCLI(t, root, env, goBin, "init", "--out", goDir, "--bundle", "zh-smoke")
	pCode, pOut, pErr := runW2bPythonCLI(t, root, env, "init", "--out", pyDir, "--bundle", "zh-smoke")
	if gCode != 0 || pCode != 0 {
		t.Fatalf("init codes: go=%d (%s) py=%d (%s)", gCode, gErr, pCode, pErr)
	}
	if normalizeInitEnvelope(t, "go init", gOut, goDir) != normalizeInitEnvelope(t, "py init", pOut, pyDir) {
		t.Errorf("init envelope mismatch:\nGO: %s\nPY: %s", gOut, pOut)
	}
	goPrep, err := os.ReadFile(filepath.Join(goDir, "preparation.json"))
	if err != nil {
		t.Fatalf("read go preparation.json: %v", err)
	}
	pyPrep, err := os.ReadFile(filepath.Join(pyDir, "preparation.json"))
	if err != nil {
		t.Fatalf("read py preparation.json: %v", err)
	}
	if normalizeInitEnvelope(t, "go prep", goPrep, goDir) != normalizeInitEnvelope(t, "py prep", pyPrep, pyDir) {
		t.Errorf("preparation.json mismatch:\nGO: %s\nPY: %s", goPrep, pyPrep)
	}

	// 2. init on existing directory -> output_exists (exact JSON & stderr parity).
	assertW3aParityMatch(t, root, goBin, env, []string{"init", "--out", goDir}, 2, true)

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
		symPy := link + "/../sym-py"
		gc, goS, ge := runCLI(t, root, env, goBin, "init", "--out", symGo, "--bundle", "zh-smoke")
		pc, pyS, pe := runW2bPythonCLI(t, root, env, "init", "--out", symPy, "--bundle", "zh-smoke")
		if gc != 0 || pc != 0 {
			t.Fatalf("init symlink/.. codes: go=%d (%s) py=%d (%s)", gc, ge, pc, pe)
		}
		wantGo := filepath.Join(realParent, "sym-go")
		wantPy := filepath.Join(realParent, "sym-py")
		if normalizeInitEnvelope(t, "go sym init", goS, wantGo) != normalizeInitEnvelope(t, "py sym init", pyS, wantPy) {
			t.Errorf("init symlink/.. mismatch:\nGO: %s\nPY: %s", goS, pyS)
		}
		if _, err := os.Stat(filepath.Join(wantGo, "preparation.json")); err != nil {
			t.Errorf("expected symlink/.. output at %q: %v", wantGo, err)
		}
	}

	// 4. config assets & runtime prepare error/platform parity.
	dummyModel := filepath.Join(tmp, "m.gguf")
	dummyEngine := filepath.Join(tmp, "llama-server")
	_ = os.WriteFile(dummyModel, []byte("not-gguf"), 0o600)
	_ = os.WriteFile(dummyEngine, []byte("#!/bin/sh\n"), 0o755)
	assertW3aParityMatch(t, root, goBin, env, []string{
		"config", "assets", "--model", dummyModel, "--engine", dummyEngine, "--out", filepath.Join(tmp, "assets-out"),
	}, 2, true)
	assertW3aParityMatch(t, root, goBin, env, []string{
		"runtime", "prepare", "--profile", "prism-b10743-adfffbe-win-cpu-x64",
		"--archive", dummyModel, "--out", filepath.Join(tmp, "rt-out"),
	}, 2, true)
}

func TestW3aModelCLIParity(t *testing.T) {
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
		assertW3aParityMatch(t, root, goBin, env, args, 2, true)
	}

	// 2. model acquire: RequirePinned=true must reject unpinned URLs identically to Python.
	outDir := filepath.Join(tmp, "model-out")
	acquireCases := [][]string{
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/main/a.gguf", "--out", outDir},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--timeout-seconds", "0"},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--proxy-origin", ""},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--token-env", ""},
		{"model", "acquire", "--source", "https://huggingface.co/owner/repo/blob/0123456789abcdef0123456789abcdef01234567/a.gguf", "--out", outDir, "--token-env", "NONEXISTENT_W3A_TOKEN_ENV_999"},
	}
	for _, args := range acquireCases {
		assertW3aParityMatch(t, root, goBin, env, args, 2, true)
	}

	// 3. model acquire-polystrata error envelopes & dedupe_cause stderr parity.
	missingInst := filepath.Join(tmp, "missing-installation.json")
	psCases := [][]string{
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b"},
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b", "--timeout-seconds", "0"},
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b", "--proxy-origin", ""},
		{"model", "acquire-polystrata", "--installation", missingInst, "--family", "qwen", "--model", "9b", "--context", "0"},
	}
	for _, args := range psCases {
		assertW3aParityMatch(t, root, goBin, env, args, 2, true)
	}
}
