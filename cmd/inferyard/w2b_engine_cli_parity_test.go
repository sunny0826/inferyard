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

func TestW2bEngineDetectCLIParity(t *testing.T) {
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
	args := []string{"engine", "detect", "--extra-path", llamaPath, "--extra-path", mlxVenv}
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, args...)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("engine detect codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	goCanon := canonicalizeJSON(t, "go engine detect", goOut)
	pyCanon := canonicalizeJSON(t, "py engine detect", pyOut)
	if goCanon != pyCanon {
		t.Errorf("engine detect canonical mismatch:\nGO: %s\nPY: %s", goCanon, pyCanon)
	}
	if !strings.Contains(goCanon, llamaPath) || !strings.Contains(goCanon, `"family":"mlx-lm"`) {
		t.Errorf("expected extra-path candidates in output: %s", goCanon)
	}
}

func normalizeInitOut(t *testing.T, label string, raw []byte) string {
	t.Helper()
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("%s invalid JSON: %v\nraw=%s", label, err, raw)
	}
	doc := val.(map[string]any)
	if det, ok := doc["details"].(map[string]any); ok {
		if _, hasOut := det["out"]; hasOut {
			det["out"] = "<OUT>"
		}
	}
	out, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatalf("%s marshal: %v", label, err)
	}
	return string(out)
}

func TestW2bEngineInitInstallationCLIParity(t *testing.T) {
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

	// 1. Valid init-installation parity + identical on-disk JSON content.
	goOutPath := filepath.Join(tmp, "go-inst.json")
	pyOutPath := filepath.Join(tmp, "py-inst.json")
	goCode, goOut, goErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", goOutPath,
	)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", pyOutPath,
	)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("init-installation codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	if normalizeInitOut(t, "go init", goOut) != normalizeInitOut(t, "py init", pyOut) {
		t.Errorf("init-installation envelope mismatch:\nGO: %s\nPY: %s", goOut, pyOut)
	}
	goFile, err := os.ReadFile(goOutPath)
	if err != nil {
		t.Fatal(err)
	}
	pyFile, err := os.ReadFile(pyOutPath)
	if err != nil {
		t.Fatal(err)
	}
	if canonicalizeJSON(t, "go inst file", goFile) != canonicalizeJSON(t, "py inst file", pyFile) {
		t.Errorf("written installation JSON differs:\nGO: %s\nPY: %s", goFile, pyFile)
	}

	// 2. Existing output path -> exit 2 output_exists parity.
	goDupCode, goDupOut, _ := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", goOutPath,
	)
	pyDupCode, pyDupOut, _ := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath, "--out", pyOutPath,
	)
	if goDupCode != 2 || pyDupCode != 2 {
		t.Fatalf("output_exists codes: go=%d py=%d want 2", goDupCode, pyDupCode)
	}
	if canonicalizeJSON(t, "go dup", goDupOut) != canonicalizeJSON(t, "py dup", pyDupOut) {
		t.Errorf("output_exists mismatch:\nGO: %s\nPY: %s", goDupOut, pyDupOut)
	}

	// 3. Explicit --working-directory + repeatable --runtime-root & non-strata --data-dir parity.
	goCustom := filepath.Join(tmp, "go-custom.json")
	pyCustom := filepath.Join(tmp, "py-custom.json")
	customBase := []string{
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath,
		"--working-directory", exeDir, "--runtime-root", exeDir, "--runtime-root", tmp,
	}
	gCustCode, gCustOut, gCustErr := runCLI(t, root, env, goBin, append(append([]string{}, customBase...), "--out", goCustom)...)
	pCustCode, pCustOut, pCustErr := runW2bPythonCLI(t, root, env, append(append([]string{}, customBase...), "--out", pyCustom)...)
	if gCustCode != 0 || pCustCode != 0 {
		t.Fatalf("custom init codes: go=%d (%s) py=%d (%s)", gCustCode, gCustErr, pCustCode, pCustErr)
	}
	if normalizeInitOut(t, "go custom init", gCustOut) != normalizeInitOut(t, "py custom init", pCustOut) {
		t.Errorf("custom init mismatch:\nGO: %s\nPY: %s", gCustOut, pCustOut)
	}
	gDataCode, gDataOut, _ := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath,
		"--data-dir", tmp, "--out", filepath.Join(tmp, "go-data.json"),
	)
	pDataCode, pDataOut, _ := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath,
		"--data-dir", tmp, "--out", filepath.Join(tmp, "py-data.json"),
	)
	if gDataCode != 2 || pDataCode != 2 || canonicalizeJSON(t, "go data-dir", gDataOut) != canonicalizeJSON(t, "py data-dir", pDataOut) {
		t.Errorf("non-strata --data-dir mismatch: go=%d (%s) py=%d (%s)", gDataCode, gDataOut, pDataCode, pDataOut)
	}

	// 4. Invalid --family & missing required flags -> exit 2 invalid_input.
	for _, bad := range [][]string{
		{"engine", "init-installation", "--family", "lmstudio", "--executable", exePath, "--out", filepath.Join(tmp, "x.json")},
		{"engine", "init-installation", "--family", "llama-cpp", "--executable", exePath},
		{"engine", "init-installation", "--executable", exePath, "--out", filepath.Join(tmp, "x.json")},
	} {
		gCode, gOut, _ := runCLI(t, root, env, goBin, bad...)
		pCode, _, _ := runW2bPythonCLI(t, root, env, bad...)
		if gCode != 2 || pCode != 2 {
			t.Errorf("%v codes: go=%d py=%d want 2", bad, gCode, pCode)
		}
		if !strings.Contains(string(gOut), `"invalid_input"`) {
			t.Errorf("%v expected invalid_input: %s", bad, gOut)
		}
	}
}

func TestW2bEngineSymlinkDotDotCLIParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink/.. fixture requires POSIX symlinks")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	home := filepath.Join(tmp, "home")
	_ = os.MkdirAll(home, 0o755)

	releaseDir := filepath.Join(tmp, "release")
	releaseBin := filepath.Join(releaseDir, "bin")
	if err := os.MkdirAll(releaseBin, 0o755); err != nil {
		t.Fatal(err)
	}
	llamaPath := filepath.Join(releaseDir, "llama-server")
	if err := os.WriteFile(llamaPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	activeLink := filepath.Join(tmp, "active")
	if err := os.Symlink(filepath.Join("release", "bin"), activeLink); err != nil {
		t.Fatalf("symlink active -> release/bin: %v", err)
	}

	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON": "1",
		"HOME":                home,
		"VIRTUAL_ENV":         "",
		"CONDA_PREFIX":        "",
		"POLYSTRATA_ROOT":     "",
	})

	// 1. engine detect --extra-path active/../llama-server finds release/llama-server in both CLIs.
	extraRaw := activeLink + "/../llama-server"
	detectArgs := []string{"engine", "detect", "--extra-path", extraRaw}
	goCode, goOut, goErr := runCLI(t, root, env, goBin, detectArgs...)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, detectArgs...)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("detect symlink/.. codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	goCanon := canonicalizeJSON(t, "go detect symlink/..", goOut)
	pyCanon := canonicalizeJSON(t, "py detect symlink/..", pyOut)
	if goCanon != pyCanon {
		t.Errorf("detect symlink/.. canonical mismatch:\nGO: %s\nPY: %s", goCanon, pyCanon)
	}
	if !strings.Contains(goCanon, llamaPath) {
		t.Errorf("expected %q in detect output: %s", llamaPath, goCanon)
	}

	// 2. engine init-installation --out active/../<name>.json writes under release/, NOT tmp/.
	goOutRaw := activeLink + "/../go-inst.json"
	pyOutRaw := activeLink + "/../py-inst.json"
	gInitCode, gInitOut, gInitErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", llamaPath, "--out", goOutRaw,
	)
	pInitCode, pInitOut, pInitErr := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", llamaPath, "--out", pyOutRaw,
	)
	if gInitCode != 0 || pInitCode != 0 {
		t.Fatalf("init-installation symlink/.. codes: go=%d (%s) py=%d (%s)", gInitCode, gInitErr, pInitCode, pInitErr)
	}
	if normalizeInitOut(t, "go init symlink/..", gInitOut) != normalizeInitOut(t, "py init symlink/..", pInitOut) {
		t.Errorf("init-installation symlink/.. envelope mismatch:\nGO: %s\nPY: %s", gInitOut, pInitOut)
	}
	wantGoFile := filepath.Join(releaseDir, "go-inst.json")
	wantPyFile := filepath.Join(releaseDir, "py-inst.json")
	goDisk, err := os.ReadFile(wantGoFile)
	if err != nil {
		t.Fatalf("expected Go output at %q: %v", wantGoFile, err)
	}
	pyDisk, err := os.ReadFile(wantPyFile)
	if err != nil {
		t.Fatalf("expected Python output at %q: %v", wantPyFile, err)
	}
	if canonicalizeJSON(t, "go symlink/.. inst", goDisk) != canonicalizeJSON(t, "py symlink/.. inst", pyDisk) {
		t.Errorf("written JSON differs:\nGO: %s\nPY: %s", goDisk, pyDisk)
	}
	for _, forbidden := range []string{filepath.Join(tmp, "go-inst.json"), filepath.Join(tmp, "py-inst.json")} {
		if _, statErr := os.Lstat(forbidden); !os.IsNotExist(statErr) {
			t.Errorf("must not write to collapsed root path %q", forbidden)
		}
	}
	if !strings.Contains(string(gInitOut), wantGoFile) {
		t.Errorf("expected details.out %q in Go output: %s", wantGoFile, gInitOut)
	}
}

func TestW2bEngineSharedVenvAndBackslashOutCLIParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shared symlink venv and literal backslash filename test")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON": "1",
		"HOME":                filepath.Join(tmp, "home"),
	})

	// 1. PolyStrata distribution with .venv symlinked to a shared venv.
	sharedVenv := filepath.Join(tmp, "shared-venv")
	_ = os.MkdirAll(filepath.Join(sharedVenv, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(sharedVenv, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sharedVenv, "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	dist := filepath.Join(tmp, "polystrata-dist")
	_ = os.MkdirAll(filepath.Join(dist, "serve"), 0o755)
	_ = os.MkdirAll(filepath.Join(dist, "engine-poly"), 0o755)
	_ = os.WriteFile(filepath.Join(dist, "serve", "server.py"), []byte("# server\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "setup.py"), []byte("# setup\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "engine-poly", "strata-poly"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	if err := os.Symlink(sharedVenv, filepath.Join(dist, ".venv")); err != nil {
		t.Fatalf("symlink .venv: %v", err)
	}
	polyExe := filepath.Join(dist, ".venv", "bin", "python")
	goPolyOut := filepath.Join(tmp, "go-poly.json")
	pyPolyOut := filepath.Join(tmp, "py-poly.json")
	gCode, gOut, gErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "polystrata", "--executable", polyExe, "--out", goPolyOut,
	)
	pCode, pOut, pErr := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "polystrata", "--executable", polyExe, "--out", pyPolyOut,
	)
	if gCode != 0 || pCode != 0 {
		t.Fatalf("shared venv polystrata codes: go=%d (%s) py=%d (%s)", gCode, gErr, pCode, pErr)
	}
	if normalizeInitOut(t, "go shared poly", gOut) != normalizeInitOut(t, "py shared poly", pOut) {
		t.Errorf("shared venv polystrata mismatch:\nGO: %s\nPY: %s", gOut, pOut)
	}
	if !strings.Contains(string(gOut), `"working_directory":"`+dist+`"`) {
		t.Errorf("expected working_directory=%q in output: %s", dist, gOut)
	}

	// 2. POSIX literal backslash filename (lab\run.json) must not split into lab/run.json.
	llamaPath := filepath.Join(tmp, "llama-server")
	_ = os.WriteFile(llamaPath, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	goBS := filepath.Join(tmp, `lab\go-run.json`)
	pyBS := filepath.Join(tmp, `lab\py-run.json`)
	gbCode, gbOut, gbErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", llamaPath, "--out", goBS,
	)
	pbCode, pbOut, pbErr := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", llamaPath, "--out", pyBS,
	)
	if gbCode != 0 || pbCode != 0 {
		t.Fatalf("backslash out codes: go=%d (%s) py=%d (%s)", gbCode, gbErr, pbCode, pbErr)
	}
	if normalizeInitOut(t, "go backslash", gbOut) != normalizeInitOut(t, "py backslash", pbOut) {
		t.Errorf("backslash out mismatch:\nGO: %s\nPY: %s", gbOut, pbOut)
	}
	if _, err := os.Lstat(goBS); err != nil {
		t.Fatalf("expected literal backslash file %q: %v", goBS, err)
	}
	if _, err := os.Lstat(filepath.Join(tmp, "lab")); !os.IsNotExist(err) {
		t.Fatalf("must not create directory %q on POSIX", filepath.Join(tmp, "lab"))
	}
}
