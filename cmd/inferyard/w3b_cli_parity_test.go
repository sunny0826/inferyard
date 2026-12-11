package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/config"
	"inferyard/internal/contracts/schemas"
	"inferyard/internal/evidence"
)

func assertServePlanSchema(t *testing.T, label string, raw []byte) {
	t.Helper()
	sch, err := schemas.Compile("serve_plan")
	if err != nil {
		t.Fatalf("compile serve_plan schema: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s invalid JSON: %v", label, err)
	}
	if err := sch.Validate(doc); err != nil {
		t.Fatalf("%s failed serve_plan.schema.json validation: %v\nraw=%s", label, err, raw)
	}
}

func TestW3bMissingSubcommandsAndHelp(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	badCases := [][]string{
		{"serve"},
		{"serve", "unknown"},
		{"serve", "prepare"},
		{"serve", "prepare", "--", "--help"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--context-size", "4096", "--out", "o", "--json=false"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--installation", "i", "--context-size", "4096", "--out", "o"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--context-size", "0", "--out", "o"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--context-size", "4096", "--port", "0", "--out", "o"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--context-size", "4096", "--port", "70000", "--out", "o"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--context-size", "4096", "--out", "o", "extra"},
		{"serve", "prepare", "--model", "m", "--engine", "e", "--context-size", "4096", "--out", "o", "--unknown"},
		{"config", "create"},
		{"config", "create", "--", "--help"},
		{"config", "create", "--engine", "e", "--bundle", "zh-smoke", "--out", "a", "--out", "b"},
		{"config", "create", "--engine", "e", "--installation", "i", "--bundle", "zh-smoke", "--out", "a", "--model", "m", "--results", "r"},
		{"config", "create", "--installation", "i", "--bundle", "zh-smoke", "--out", "a"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--profile", "context-speed"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--context-size", "0"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--max-tokens", "0"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--timeout-seconds", "0"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--service-pid", "0"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--prompt-cache", "bad"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--reasoning-mode", "bad"},
		{"config", "create", "--engine", "e", "--profile", "context-speed", "--context-size", "65536", "--reasoning-mode", "on", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a"},
		{"config", "create", "--engine", "e", "--profile", "context-speed", "--context-size", "4096", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a"},
		{"config", "create", "--engine", "e", "--profile", "context-speed", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a"},
		{"config", "create", "--engine", "e", "--bundle", "zh-smoke", "--out", "a"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--port", "0"},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--model-repo", "   "},
		{"config", "create", "--installation", "i", "--model", "m", "--results", "r", "--bundle", "zh-smoke", "--out", "a", "--model-revision", ""},
		{"config", "bind"},
		{"config", "bind", "--", "--help"},
		{"config", "bind", "--candidate", "c", "--pid", "1", "--endpoint", "http://127.0.0.1:8080", "--out", "o", "extra"},
		{"config", "bind", "--candidate", "c", "--pid", "0", "--endpoint", "http://127.0.0.1:8080", "--out", "o"},
		{"config", "bind", "--candidate", "c", "--pid", "1", "--endpoint", "http://example.com:8080", "--out", "o"},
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
		{"serve", "-h"},
		{"serve", "--help"},
		{"serve", "prepare", "-h"},
		{"serve", "prepare", "--help"},
		{"serve", "prepare", "--model", "x", "--help"},
		{"config", "-h"},
		{"config", "--help"},
		{"config", "create", "-h"},
		{"config", "create", "--help"},
		{"config", "create", "--bundle", "zh-smoke", "--help"},
		{"config", "bind", "-h"},
		{"config", "bind", "--help"},
		{"config", "bind", "--candidate", "x", "--help"},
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

func TestW3bServePrepareCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	gguf := w3bWriteGGUF(t, filepath.Join(tmp, "models", "qwen3.gguf"), "Qwen3-W3b", 16384)
	llamaDir := filepath.Join(tmp, "engines", "llama-bin")
	llamaExe := w3bFakeLlamaBin(t, llamaDir)
	llamaInst := w3bWriteInstallation(t, filepath.Join(llamaDir, "installation.json"), "llama-cpp", llamaExe, llamaDir)

	outComm := filepath.Join(tmp, "serve-comm")
	_, gFiles := w3bRunAndSnapshot(t, "serve-comm", root, goBin, env, []string{
		"serve", "prepare", "--model", gguf, "--engine", llamaExe,
		"--context-size", "4096", "--port", "48941", "--out", outComm, "--json",
	}, outComm)
	assertServePlanSchema(t, "serve-comm", gFiles[outComm+"/serve-plan.json"])

	outLocal := filepath.Join(tmp, "serve-local")
	_, gFiles = w3bRunAndSnapshot(t, "serve-local", root, goBin, env, []string{
		"serve", "prepare", "--model", gguf, "--installation", llamaInst,
		"--context-size", "4096", "--port", "48942", "--out", outLocal,
	}, outLocal)
	assertServePlanSchema(t, "serve-local", gFiles[outLocal+"/serve-plan.json"])

	assertGoCLIExpect(t, root, goBin, env, []string{
		"serve", "prepare", "--model", gguf, "--engine", llamaExe,
		"--context-size", "32768", "--out", filepath.Join(tmp, "serve-ctx-err"),
	}, 2, true)
	existingFile := filepath.Join(tmp, "not-a-dir.txt")
	_ = os.WriteFile(existingFile, []byte("x"), 0o600)
	assertGoCLIExpect(t, root, goBin, env, []string{
		"serve", "prepare", "--model", gguf, "--engine", llamaExe,
		"--context-size", "4096", "--out", existingFile,
	}, 2, true)
	if runtime.GOOS != "windows" {
		realTarget := filepath.Join(tmp, "serve-real-dir")
		_ = os.MkdirAll(realTarget, 0o755)
		outLink := filepath.Join(tmp, "serve-out-link")
		if err := os.Symlink(realTarget, outLink); err == nil {
			assertGoCLIExpect(t, root, goBin, env, []string{
				"serve", "prepare", "--model", gguf, "--engine", llamaExe,
				"--context-size", "4096", "--out", outLink,
			}, 2, true)
		}
		realParent := filepath.Join(tmp, "sym-parent")
		realSub := filepath.Join(realParent, "sub")
		_ = os.MkdirAll(realSub, 0o755)
		_ = w3bWriteGGUF(t, filepath.Join(realParent, "sym-model .gguf"), "SymModel", 16384)
		link := filepath.Join(tmp, "link-sub")
		if err := os.Symlink(realSub, link); err != nil {
			t.Fatal(err)
		}
		realOut := filepath.Join(realParent, "serve-out ")
		_, symFiles := w3bRunAndSnapshot(t, "serve-symlink-space", root, goBin, env, []string{
			"serve", "prepare", "--model", link + "/../sym-model .gguf",
			"--engine", llamaExe, "--context-size", "4096", "--out", link + "/../serve-out ",
		}, realOut)
		assertServePlanSchema(t, "serve-symlink-space", symFiles[realOut+"/serve-plan.json"])
	}
}

func TestW3bConfigCreateCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	gguf := w3bWriteGGUF(t, filepath.Join(tmp, "models", "qwen3.gguf"), "Qwen3-Create", 131072)
	llamaDir := filepath.Join(tmp, "engines", "llama-bin")
	llamaExe := w3bFakeLlamaBin(t, llamaDir)
	llamaInst := w3bWriteInstallation(t, filepath.Join(llamaDir, "installation.json"), "llama-cpp", llamaExe, llamaDir)
	results := filepath.Join(tmp, "results")

	outSingle := filepath.Join(tmp, "cand-single")
	_, gFiles := w3bRunAndSnapshot(t, "create-local-single", root, goBin, env, []string{
		"config", "create", "--installation", llamaInst, "--model", gguf, "--results", results,
		"--bundle", "zh-smoke", "--out", outSingle,
		"--prompt-cache", "disabled", "--reasoning-mode", "off",
		"--served-model", "w3b-alias", "--max-tokens", "512",
		"--timeout-seconds", "120", "--port", "48943",
		"--model-repo", "org/qwen3", "--model-revision", "rev1",
	}, outSingle)
	gCfg, err := config.ParseTOML(gFiles[outSingle+"/candidate.toml"], "config", "invalid")
	if err != nil {
		t.Fatalf("parse candidate.toml: %v", err)
	}
	if mdl := gCfg["model"].(map[string]any); mdl["repo"] != "org/qwen3" || mdl["revision"] != "rev1" {
		t.Errorf("unexpected model metadata: %+v", mdl)
	}
	if dCode, dOut, dErr := runCLI(t, root, env, goBin, "config", "describe", "--candidate", filepath.Join(outSingle, "candidate.toml")); dCode != 0 {
		t.Fatalf("config describe created candidate failed (%d): %s\n%s", dCode, dErr, dOut)
	}

	outDirect := filepath.Join(tmp, "cand-direct-eng")
	_, dFiles := w3bRunAndSnapshot(t, "create-local-direct-engine", root, goBin, env, []string{
		"config", "create", "--engine", llamaExe, "--model", gguf, "--results", results,
		"--bundle", "zh-smoke", "--out", outDirect, "--port", "48947",
	}, outDirect)
	if len(dFiles[outDirect+"/candidate.toml"]) == 0 {
		t.Fatalf("expected non-empty candidate.toml under %s", outDirect)
	}

	outB1, outB2 := filepath.Join(tmp, "cand-batch-1"), filepath.Join(tmp, "cand-batch-2")
	_, bFiles := w3bRunAndSnapshot(t, "create-local-batch", root, goBin, env, []string{
		"config", "create", "--installation", llamaInst, "--model", gguf, "--results", results,
		"--bundle", "zh-smoke", "--out", outB1,
		"--bundle", "zh-svg-pelican", "--out", outB2, "--port", "48944",
	}, outB1, outB2)
	if len(bFiles[outB1+"/candidate.toml"]) == 0 || len(bFiles[outB2+"/candidate.toml"]) == 0 {
		t.Fatalf("expected candidate.toml in both batch dirs")
	}

	dupCanon, _ := assertGoCLIExpect(t, root, goBin, env, []string{
		"config", "create", "--installation", llamaInst, "--model", gguf, "--results", results,
		"--bundle", "zh-smoke", "--out", outSingle,
	}, 2, true)
	if !strings.Contains(dupCanon, `"output_exists"`) {
		t.Errorf("expected output_exists: %s", dupCanon)
	}
	wsDir := filepath.Join(tmp, "ws-no-pf")
	if initCode, _, initErr := runCLI(t, root, env, goBin, "init", "--out", wsDir, "--bundle", "zh-smoke"); initCode != 0 {
		t.Fatalf("init workspace failed: code=%d stderr=%s", initCode, initErr)
	}
	assertGoCLIExpect(t, root, goBin, env, []string{
		"config", "create", "--workspace", wsDir, "--engine", llamaExe,
		"--bundle", "zh-smoke", "--out", filepath.Join(tmp, "cand-ws-err"),
	}, 2, true)
	assertGoCLIExpect(t, root, goBin, env, []string{
		"config", "create", "--engine", llamaExe, "--profile", "context-speed", "--context-size", "65536",
		"--model", gguf, "--results", results, "--bundle", "zh-context-speed",
		"--out", filepath.Join(tmp, "cand-prompt-cache-err"), "--prompt-cache", "disabled",
	}, 2, true)

	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		outCS := filepath.Join(tmp, "cand-comm-cs")
		_, csFiles := w3bRunAndSnapshot(t, "create-comm-cs", root, goBin, env, []string{
			"config", "create", "--engine", llamaExe, "--profile", "context-speed", "--context-size", "65536",
			"--model", gguf, "--results", results, "--bundle", "zh-context-speed",
			"--out", outCS, "--port", "48945",
		}, outCS)
		if len(csFiles[outCS+"/candidate.toml"]) == 0 {
			t.Fatalf("expected context-speed candidate.toml")
		}
	}

	if runtime.GOOS != "windows" {
		realParent := filepath.Join(tmp, "create-sym-parent")
		realSub := filepath.Join(realParent, "sub")
		_ = os.MkdirAll(realSub, 0o755)
		link := filepath.Join(tmp, "create-link")
		if err := os.Symlink(realSub, link); err != nil {
			t.Fatal(err)
		}
		realOut := filepath.Join(realParent, "cand-sym ")
		w3bRunAndSnapshot(t, "create-symlink-space", root, goBin, env, []string{
			"config", "create", "--installation", llamaInst, "--model", gguf, "--results", results,
			"--bundle", "zh-smoke", "--out", link + "/../cand-sym ", "--port", "48946",
		}, realOut)
		if _, err := evidence.ResolvePathStrict(filepath.Join(realOut, "candidate.toml")); err != nil {
			t.Errorf("expected candidate.toml at %s: %v", realOut, err)
		}
	}
}
