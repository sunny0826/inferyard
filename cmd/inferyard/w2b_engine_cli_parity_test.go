package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func makeW2bFakeVenv(t *testing.T, venvDir, distName string) string {
	t.Helper()
	binDir := "bin"
	pyName := "python"
	siteParts := []string{"lib", "python3.12", "site-packages"}
	if runtime.GOOS == "windows" {
		binDir = "Scripts"
		pyName = "python.exe"
		siteParts = []string{"Lib", "site-packages"}
	}
	if err := os.MkdirAll(filepath.Join(venvDir, binDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venvDir, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pyBin := filepath.Join(venvDir, binDir, pyName)
	if err := os.WriteFile(pyBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(append([]string{venvDir}, append(siteParts, distName)...)...)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	return pyBin
}

func TestW2bEngineDetectCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	home := filepath.Join(tmp, "home")
	_ = os.MkdirAll(home, 0o755)

	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	llamaDir := filepath.Join(tmp, "llama ")
	if runtime.GOOS == "windows" {
		llamaDir = filepath.Join(tmp, "llama")
	}
	if err := os.MkdirAll(llamaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	llamaPath := filepath.Join(llamaDir, exeName)
	if err := os.WriteFile(llamaPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mlxVenv := filepath.Join(tmp, "mlx-env")
	makeW2bFakeVenv(t, mlxVenv, "mlx_lm")

	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON": "1",
		"HOME":                home,
		"VIRTUAL_ENV":         "",
		"CONDA_PREFIX":        "",
		"POLYSTRATA_ROOT":     "",
	})
	goCode, goOut, goErr := runCLI(t, root, env, goBin, "engine", "detect", "--extra-path", llamaPath, "--extra-path", mlxVenv)
	if goCode != 0 {
		t.Fatalf("engine detect exit=%d (%s)", goCode, goErr)
	}
	goCanon := canonicalizeJSON(t, "engine detect", goOut)
	doc := decodeJSONMap(t, "engine detect", goOut)
	if doc["command"] != "engine detect" || doc["status"] != "detected" {
		t.Fatalf("unexpected engine detect envelope: %s", goCanon)
	}
	if !strings.Contains(goCanon, canonicalJSONStringBody(t, llamaPath)) || !strings.Contains(goCanon, `"family":"mlx-lm"`) {
		t.Errorf("expected extra-path candidates in output: %s", goCanon)
	}
}

func TestW2bEngineInitInstallationCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	exeDir := filepath.Join(tmp, "bin ")
	if runtime.GOOS == "windows" {
		exeDir = filepath.Join(tmp, "bin")
	}
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(exeDir, exeName)
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Valid init-installation + on-disk JSON content & engine check round-trip.
	goOutPath := filepath.Join(tmp, "go-inst.json")
	goCode, goOut, goErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", goOutPath,
	)
	if goCode != 0 {
		t.Fatalf("init-installation exit=%d (%s)", goCode, goErr)
	}
	doc := decodeJSONMap(t, "init-installation", goOut)
	if doc["command"] != "engine init-installation" || doc["status"] != "prepared" {
		t.Fatalf("unexpected envelope: %s", goOut)
	}
	goFile, err := os.ReadFile(goOutPath)
	if err != nil {
		t.Fatal(err)
	}
	parsedFile, err := canonicaljson.ParseStrict(goFile)
	if err != nil {
		t.Fatalf("written installation JSON invalid: %v", err)
	}
	instDoc := parsedFile.(map[string]any)
	if instDoc["family"] != "llama-cpp" || instDoc["executable"] != exePath || instDoc["definition"] != "local-engine-installation.v1" {
		t.Errorf("unexpected installation JSON: %s", goFile)
	}

	// 2. Existing output path -> exit 2 output_exists.
	goDupCode, goDupOut, _ := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", goOutPath,
	)
	if goDupCode != 2 || !strings.Contains(string(goDupOut), `"output_exists"`) {
		t.Fatalf("output_exists: code=%d out=%s, want 2/output_exists", goDupCode, goDupOut)
	}

	// 3. Explicit --working-directory + repeatable --runtime-root & non-strata --data-dir rejection.
	goCustom := filepath.Join(tmp, "go-custom.json")
	gCustCode, gCustOut, gCustErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath,
		"--working-directory", exeDir, "--runtime-root", exeDir, "--runtime-root", tmp,
		"--out", goCustom,
	)
	if gCustCode != 0 {
		t.Fatalf("custom init exit=%d (%s) out=%s", gCustCode, gCustErr, gCustOut)
	}
	custRaw, err := os.ReadFile(goCustom)
	if err != nil {
		t.Fatal(err)
	}
	custDoc := decodeJSONMap(t, "custom inst", custRaw)
	if roots, _ := custDoc["runtime_roots"].([]any); len(roots) != 2 {
		t.Errorf("expected 2 runtime_roots, got %+v", custDoc["runtime_roots"])
	}
	gDataCode, gDataOut, _ := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath,
		"--data-dir", tmp, "--out", filepath.Join(tmp, "go-data.json"),
	)
	if gDataCode != 2 || !strings.Contains(string(gDataOut), `"local_engine_data_dir_polystrata_only"`) {
		t.Errorf("non-strata --data-dir: code=%d out=%s, want 2/local_engine_data_dir_polystrata_only", gDataCode, gDataOut)
	}

	// 4. Invalid --family & missing required flags -> exit 2 invalid_input.
	for _, bad := range [][]string{
		{"engine", "init-installation", "--family", "lmstudio", "--executable", exePath, "--out", filepath.Join(tmp, "x.json")},
		{"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath},
		{"engine", "init-installation", "--executable", exePath, "--out", filepath.Join(tmp, "x.json")},
	} {
		gCode, gOut, _ := runCLI(t, root, env, goBin, bad...)
		if gCode != 2 || !strings.Contains(string(gOut), `"invalid_input"`) {
			t.Errorf("%v: code=%d out=%s, want 2/invalid_input", bad, gCode, gOut)
		}
	}
}
