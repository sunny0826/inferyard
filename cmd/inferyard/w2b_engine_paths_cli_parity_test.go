package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestW2bEngineSymlinkDotDotCLI(t *testing.T) {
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

	// 1. engine detect --extra-path active/../llama-server finds release/llama-server.
	extraRaw := activeLink + "/../llama-server"
	goCode, goOut, goErr := runCLI(t, root, env, goBin, "engine", "detect", "--extra-path", extraRaw)
	if goCode != 0 {
		t.Fatalf("detect symlink/.. exit=%d (%s)", goCode, goErr)
	}
	goCanon := canonicalizeJSON(t, "detect symlink/..", goOut)
	if !strings.Contains(goCanon, llamaPath) {
		t.Errorf("expected %q in detect output: %s", llamaPath, goCanon)
	}

	// 2. engine init-installation --out active/../go-inst.json writes under release/, NOT tmp/.
	goOutRaw := activeLink + "/../go-inst.json"
	gInitCode, gInitOut, gInitErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", llamaPath, "--out", goOutRaw,
	)
	if gInitCode != 0 {
		t.Fatalf("init-installation symlink/.. exit=%d (%s)", gInitCode, gInitErr)
	}
	wantGoFile := filepath.Join(releaseDir, "go-inst.json")
	if _, err := os.ReadFile(wantGoFile); err != nil {
		t.Fatalf("expected Go output at %q: %v", wantGoFile, err)
	}
	if _, statErr := os.Lstat(filepath.Join(tmp, "go-inst.json")); !os.IsNotExist(statErr) {
		t.Errorf("must not write to collapsed root path %q", filepath.Join(tmp, "go-inst.json"))
	}
	if !strings.Contains(string(gInitOut), wantGoFile) {
		t.Errorf("expected details.out %q in Go output: %s", wantGoFile, gInitOut)
	}
}

func TestW2bEngineSharedVenvAndBackslashOutCLI(t *testing.T) {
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
	gCode, gOut, gErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "polystrata", "--executable", polyExe, "--out", goPolyOut,
	)
	if gCode != 0 {
		t.Fatalf("shared venv polystrata exit=%d (%s)", gCode, gErr)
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
	if gdCode != 0 {
		t.Fatalf("detect shared python3 exit=%d (%s)", gdCode, gdErr)
	}
	if !strings.Contains(string(gdOut), `"executable":"`+polyExe3+`"`) {
		t.Errorf("expected executable=%q in detect output: %s", polyExe3, gdOut)
	}

	// 1b2. When .venv symlinks to sibling venv and --extra-path points to venv/bin/python3,
	// search .venv first without aliasing venv/bin as preferred for .venv.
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
	if gsCode != 0 {
		t.Fatalf("detect sibling .venv->venv exit=%d (%s)", gsCode, gsErr)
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
	gDotCode, gDotOut, gDotErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "polystrata", "--executable", dotExe, "--out", goDotOut,
	)
	if gDotCode != 0 {
		t.Fatalf("dot-segment polystrata exit=%d (%s)", gDotCode, gDotErr)
	}
	if !strings.Contains(string(gDotOut), `"working_directory":"`+plainDist+`"`) {
		t.Errorf("expected working_directory=%q in dot-segment output: %s", plainDist, gDotOut)
	}

	// 2. POSIX literal backslash filename (lab\go-run.json) must not split into lab/go-run.json.
	llamaPath := filepath.Join(tmp, "llama-server")
	_ = os.WriteFile(llamaPath, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	goBS := filepath.Join(tmp, `lab\go-run.json`)
	gbCode, _, gbErr := runCLI(t, root, env, goBin,
		"engine", "init-installation", "--family", "llama-cpp", "--executable", llamaPath, "--out", goBS,
	)
	if gbCode != 0 {
		t.Fatalf("backslash out exit=%d (%s)", gbCode, gbErr)
	}
	if _, err := os.Lstat(goBS); err != nil {
		t.Fatalf("expected literal backslash file %q: %v", goBS, err)
	}
	if _, err := os.Lstat(filepath.Join(tmp, "lab")); !os.IsNotExist(err) {
		t.Fatalf("must not create directory %q on POSIX", filepath.Join(tmp, "lab"))
	}
}
