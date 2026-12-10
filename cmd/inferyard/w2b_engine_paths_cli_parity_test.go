package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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

	// 1. PolyStrata distribution with .venv symlinked to a shared venv (both python and python3).
	sharedVenv := filepath.Join(tmp, "shared-venv")
	_ = os.MkdirAll(filepath.Join(sharedVenv, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(sharedVenv, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sharedVenv, "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(filepath.Join(sharedVenv, "bin", "python3"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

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

	// 1b. engine detect --extra-path "$dist/.venv/bin/python3" preserves explicit python3 over python.
	polyExe3 := filepath.Join(dist, ".venv", "bin", "python3")
	detectEnv := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON": "1",
		"HOME":                filepath.Join(tmp, "home"),
		"VIRTUAL_ENV":         "",
		"CONDA_PREFIX":        "",
		"POLYSTRATA_ROOT":     "",
	})
	gdCode, gdOut, gdErr := runCLI(t, root, detectEnv, goBin, "engine", "detect", "--extra-path", polyExe3)
	pdCode, pdOut, pdErr := runW2bPythonCLI(t, root, detectEnv, "engine", "detect", "--extra-path", polyExe3)
	if gdCode != 0 || pdCode != 0 {
		t.Fatalf("detect shared python3 codes: go=%d (%s) py=%d (%s)", gdCode, gdErr, pdCode, pdErr)
	}
	if canonicalizeJSON(t, "go detect py3", gdOut) != canonicalizeJSON(t, "py detect py3", pdOut) {
		t.Errorf("detect shared python3 mismatch:\nGO: %s\nPY: %s", gdOut, pdOut)
	}
	if !strings.Contains(string(gdOut), `"executable":"`+polyExe3+`"`) {
		t.Errorf("expected executable=%q in detect output: %s", polyExe3, gdOut)
	}

	// 1b2. When .venv symlinks to sibling venv and --extra-path points to venv/bin/python3,
	// both Go and Python search .venv first without aliasing venv/bin as preferred for .venv.
	sibDist := filepath.Join(tmp, "polystrata-sib")
	_ = os.MkdirAll(filepath.Join(sibDist, "serve"), 0o755)
	_ = os.MkdirAll(filepath.Join(sibDist, "engine-poly"), 0o755)
	_ = os.MkdirAll(filepath.Join(sibDist, "venv", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(sibDist, "serve", "server.py"), []byte("# server\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sibDist, "setup.py"), []byte("# setup\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sibDist, "engine-poly", "strata-poly"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(filepath.Join(sibDist, "venv", "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sibDist, "venv", "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(filepath.Join(sibDist, "venv", "bin", "python3"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	if err := os.Symlink("venv", filepath.Join(sibDist, ".venv")); err != nil {
		t.Fatalf("symlink .venv -> venv: %v", err)
	}
	sibExe3 := filepath.Join(sibDist, "venv", "bin", "python3")
	gsCode, gsOut, gsErr := runCLI(t, root, detectEnv, goBin, "engine", "detect", "--extra-path", sibExe3)
	psCode, psOut, psErr := runW2bPythonCLI(t, root, detectEnv, "engine", "detect", "--extra-path", sibExe3)
	if gsCode != 0 || psCode != 0 {
		t.Fatalf("detect sibling .venv->venv codes: go=%d (%s) py=%d (%s)", gsCode, gsErr, psCode, psErr)
	}
	if canonicalizeJSON(t, "go detect sib", gsOut) != canonicalizeJSON(t, "py detect sib", psOut) {
		t.Errorf("detect sibling .venv->venv mismatch:\nGO: %s\nPY: %s", gsOut, psOut)
	}
	wantSibExe := filepath.Join(sibDist, ".venv", "bin", "python")
	if !strings.Contains(string(gsOut), `"executable":"`+wantSibExe+`"`) {
		t.Errorf("expected executable=%q in sibling detect output: %s", wantSibExe, gsOut)
	}

	// 1c. engine init-installation with "/./" segment in --executable.
	plainDist := filepath.Join(tmp, "polystrata-plain")
	_ = os.MkdirAll(filepath.Join(plainDist, "serve"), 0o755)
	_ = os.MkdirAll(filepath.Join(plainDist, "engine-poly"), 0o755)
	_ = os.MkdirAll(filepath.Join(plainDist, ".venv", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(plainDist, "serve", "server.py"), []byte("# server\n"), 0o644)
	_ = os.WriteFile(filepath.Join(plainDist, "setup.py"), []byte("# setup\n"), 0o644)
	_ = os.WriteFile(filepath.Join(plainDist, "engine-poly", "strata-poly"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(filepath.Join(plainDist, ".venv", "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	_ = os.WriteFile(filepath.Join(plainDist, ".venv", "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	dotExe := filepath.Join(plainDist, ".venv", "bin") + "/./python"
	goDotOut := filepath.Join(tmp, "go-dot-poly.json")
	pyDotOut := filepath.Join(tmp, "py-dot-poly.json")
	gDotCode, gDotOut, gDotErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "polystrata", "--executable", dotExe, "--out", goDotOut,
	)
	pDotCode, pDotOut, pDotErr := runW2bPythonCLI(t, root, env,
		"engine", "init-installation", "--family", "polystrata", "--executable", dotExe, "--out", pyDotOut,
	)
	if gDotCode != 0 || pDotCode != 0 {
		t.Fatalf("dot-segment polystrata codes: go=%d (%s) py=%d (%s)", gDotCode, gDotErr, pDotCode, pDotErr)
	}
	if normalizeInitOut(t, "go dot poly", gDotOut) != normalizeInitOut(t, "py dot poly", pDotOut) {
		t.Errorf("dot-segment polystrata mismatch:\nGO: %s\nPY: %s", gDotOut, pDotOut)
	}
	if !strings.Contains(string(gDotOut), `"working_directory":"`+plainDist+`"`) {
		t.Errorf("expected working_directory=%q in dot-segment output: %s", plainDist, gDotOut)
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
