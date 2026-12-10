package engines

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeTestFile(t *testing.T, p string, content []byte, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, content, mode); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func makeTestVenv(t *testing.T, venvDir string, family string) string {
	t.Helper()
	writeTestFile(t, filepath.Join(venvDir, "pyvenv.cfg"), []byte("home = /usr/bin\nversion = 3.12.0\n"), 0o644)
	py := writeTestFile(t, filepath.Join(venvDir, "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	site := filepath.Join(venvDir, "lib", "python3.12", "site-packages")
	switch family {
	case "mlx-lm":
		writeTestFile(t, filepath.Join(site, "mlx_lm", "__init__.py"), []byte(""), 0o644)
	case "vllm":
		writeTestFile(t, filepath.Join(site, "vllm", "entrypoints", "openai", "api_server.py"), []byte(""), 0o644)
	case "omlx":
		writeTestFile(t, filepath.Join(site, "omlx", "cli.py"), []byte(""), 0o644)
	}
	return py
}

func makeTestStrataLayout(t *testing.T, root string) (string, string) {
	t.Helper()
	term := filepath.Join(root, "terminal", "0.1.74")
	writeTestFile(t, filepath.Join(term, "serve", "server.py"), []byte("# server\n"), 0o644)
	writeTestFile(t, filepath.Join(term, "setup.py"), []byte("# setup\n"), 0o644)
	py := writeTestFile(t, filepath.Join(root, ".venv", "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	writeTestFile(t, filepath.Join(root, ".venv", "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	sys, _ := currentPlatform()
	marker := "0.1.74-macos-arm64-metal"
	binName := "strata"
	if sys == "Linux" {
		marker = "0.1.74-linux-x86_64-cuda"
	} else if sys == "Windows" {
		marker = "0.1.74-windows-x86_64-cuda"
		binName = "strata.exe"
	}
	eng := writeTestFile(
		t,
		filepath.Join(root, "components", "shapes", "q4_lite", "engine", marker, binName),
		[]byte("#!/bin/sh\n"),
		0o755,
	)
	if err := os.MkdirAll(filepath.Join(root, "Strata-data"), 0o755); err != nil {
		t.Fatalf("mkdir Strata-data: %v", err)
	}
	return py, eng
}

func makeTestPolystrataLayout(t *testing.T, root string) string {
	t.Helper()
	writeTestFile(t, filepath.Join(root, "serve", "server.py"), []byte("# server\n"), 0o644)
	writeTestFile(t, filepath.Join(root, "setup.py"), []byte("# setup\n"), 0o644)
	py := writeTestFile(t, filepath.Join(root, ".venv", "bin", "python"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	writeTestFile(t, filepath.Join(root, ".venv", "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	sys, _ := currentPlatform()
	binName := "strata-poly"
	if sys == "Windows" {
		binName = "strata-poly.exe"
	}
	writeTestFile(t, filepath.Join(root, "engine-poly", binName), []byte("#!/bin/sh\n"), 0o755)
	writeTestFile(t, filepath.Join(root, "engine-poly", "BUILD.json"), []byte(`{"version":"v0.9.1","backend":"metal"}`), 0o644)
	writeTestFile(t, filepath.Join(root, "data", "strata-qwen.json"), []byte(`{}`), 0o644)
	return py
}

func TestDetectStandaloneVenvsOMLXPolystrataAndStrata(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	cwd := filepath.Join(tmp, "cwd")
	_ = os.MkdirAll(home, 0o755)
	_ = os.MkdirAll(cwd, 0o755)

	// 1. llama-cpp symlink with sibling lib directory
	cellarLlama := writeTestFile(t, filepath.Join(tmp, "cellar", "bin", "llama-server"), []byte("bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "cellar", "lib"), 0o755)
	llamaLink := filepath.Join(tmp, "brew", "bin", "llama-server")
	_ = os.MkdirAll(filepath.Dir(llamaLink), 0o755)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(cellarLlama, llamaLink); err != nil {
			t.Fatalf("symlink llama: %v", err)
		}
	} else {
		llamaLink = cellarLlama
	}

	// 2. mlx-lm & vllm venvs
	mlxVenv := filepath.Join(tmp, "venvs", "mlx-env")
	makeTestVenv(t, mlxVenv, "mlx-lm")
	vllmVenv := filepath.Join(home, ".venvs", "vllm-env")
	makeTestVenv(t, vllmVenv, "vllm")

	// 3. oMLX: Homebrew shebang script deduplicated to venv, standalone shim, and .app bundle
	omlxLibexec := filepath.Join(tmp, "brew", "opt", "omlx", "libexec")
	omlxPy := makeTestVenv(t, omlxLibexec, "omlx")
	omlxPyRes, _ := safeResolve(omlxPy)
	brewOMLXScript := writeTestFile(
		t,
		filepath.Join(tmp, "brew", "bin", "omlx"),
		[]byte("#!"+omlxPyRes+"\nfrom omlx.cli import main\n"),
		0o755,
	)
	homeShim := writeTestFile(t, filepath.Join(home, ".omlx", "bin", "omlx"), []byte("#!/bin/sh\n"), 0o755)
	appCLI := writeTestFile(t, filepath.Join(tmp, "Applications", "oMLX.app", "Contents", "MacOS", "omlx-cli"), []byte("macho"), 0o755)

	// 4. Deferred oMLX fallback when venv lacks omlx package
	emptyVenv := filepath.Join(tmp, "empty-venv")
	emptyPy := makeTestVenv(t, emptyVenv, "")
	emptyPyRes, _ := safeResolve(emptyPy)
	deferredScript := writeTestFile(t, filepath.Join(tmp, "deferred", "omlx"), []byte("#!"+emptyPyRes+"\n"), 0o755)

	// 5. PolyStrata and versioned Strata
	polyRoot := filepath.Join(tmp, "polystrata-dev")
	makeTestPolystrataLayout(t, polyRoot)
	strataRoot := filepath.Join(tmp, "strata-v0.2.26")
	makeTestStrataLayout(t, strataRoot)
	cfgFile := writeTestFile(t, filepath.Join(strataRoot, "install", "strata-qwen4.json"), []byte(`{}`), 0o644)
	cfgRes, _ := safeResolve(cfgFile)

	sys, _ := currentPlatform()
	env := detectEnv{
		home:     home,
		cwd:      cwd,
		system:   sys,
		getenv:   func(string) string { return "" },
		lookPath: func(string) string { return "" },
		stdLlama: nil,
		stdOMLX:  nil,
	}
	details := detectLocalEngines([]string{
		llamaLink,
		mlxVenv,
		brewOMLXScript,
		filepath.Join(tmp, "Applications", "oMLX.app"),
		deferredScript,
		polyRoot,
		strataRoot,
	}, env)

	if details["definition"] != detectDefinition {
		t.Fatalf("unexpected definition: %v", details["definition"])
	}
	if details["model_requests_sent"] != 0 {
		t.Fatalf("unexpected model_requests_sent: %v", details["model_requests_sent"])
	}
	cands, ok := details["candidates"].([]map[string]any)
	if !ok {
		t.Fatalf("candidates has unexpected type %T", details["candidates"])
	}

	// Verify sorted by (family, executable) and extra keys strictly scoped to strata/polystrata.
	byFamily := map[string][]map[string]any{}
	for i, c := range cands {
		fam := c["family"].(string)
		byFamily[fam] = append(byFamily[fam], c)
		if i > 0 {
			pf := cands[i-1]["family"].(string)
			pe := cands[i-1]["executable"].(string)
			ce := c["executable"].(string)
			if pf > fam || (pf == fam && pe > ce) {
				t.Fatalf("candidates not sorted at %d: (%s,%s) before (%s,%s)", i, pf, pe, fam, ce)
			}
		}
		_, hasDataDir := c["data_dir"]
		_, hasVersion := c["version"]
		_, hasModelCfgs := c["model_configs"]
		if isStrataFamily(fam) {
			if !hasDataDir || !hasVersion || !hasModelCfgs {
				t.Fatalf("%s candidate missing strata extra keys: %v", fam, c)
			}
		} else if hasDataDir || hasVersion || hasModelCfgs {
			t.Fatalf("non-strata family %s must not include strata extra keys: %v", fam, c)
		}
	}

	if len(byFamily["llama-cpp"]) != 1 {
		t.Fatalf("expected 1 llama-cpp candidate, got %d", len(byFamily["llama-cpp"]))
	}
	if runtime.GOOS != "windows" {
		roots := byFamily["llama-cpp"][0]["runtime_roots"].([]string)
		if len(roots) != 2 {
			t.Fatalf("expected cellar bin+lib runtime_roots, got %v", roots)
		}
	}
	if len(byFamily["mlx-lm"]) != 1 {
		t.Fatalf("expected 1 mlx-lm candidate, got %d", len(byFamily["mlx-lm"]))
	}
	if len(byFamily["vllm"]) != 1 {
		t.Fatalf("expected 1 vllm candidate, got %d", len(byFamily["vllm"]))
	}
	// Expect 4 omlx: venv python (deduped from brew script), homeShim, appCLI, deferredScript fallback.
	if len(byFamily["omlx"]) != 4 {
		t.Fatalf("expected 4 omlx candidates, got %d: %v", len(byFamily["omlx"]), byFamily["omlx"])
	}
	homeShimRes, _ := safeResolve(homeShim)
	appCLIRes, _ := safeResolve(appCLI)
	brewScriptRes, _ := safeResolve(brewOMLXScript)
	omlxExes := map[string]bool{}
	for _, c := range byFamily["omlx"] {
		omlxExes[c["executable"].(string)] = true
	}
	if !omlxExes[homeShimRes] || !omlxExes[appCLIRes] || omlxExes[brewScriptRes] {
		t.Fatalf("unexpected omlx executables: %v", omlxExes)
	}
	if len(byFamily["polystrata"]) != 1 || byFamily["polystrata"][0]["version"] != "v0.9.1" {
		t.Fatalf("unexpected polystrata candidate: %v", byFamily["polystrata"])
	}
	if len(byFamily["strata"]) != 1 || byFamily["strata"][0]["version"] != "v0.2.26" {
		t.Fatalf("unexpected strata candidate: %v", byFamily["strata"])
	}
	strataCfgs := byFamily["strata"][0]["model_configs"].([]string)
	if len(strataCfgs) != 1 || strataCfgs[0] != cfgRes {
		t.Fatalf("unexpected strata model_configs: %v (want [%s])", strataCfgs, cfgRes)
	}
}

func TestDetectIncludeSystemSitePackagesAndDuplicatePyvenvReject(t *testing.T) {
	tmp := t.TempDir()
	sysRoot := filepath.Join(tmp, "syspy")
	writeTestFile(t, filepath.Join(sysRoot, "lib", "python3.12", "site-packages", "mlx_lm", "__init__.py"), []byte(""), 0o644)
	_ = os.MkdirAll(filepath.Join(sysRoot, "bin"), 0o755)

	venvOK := filepath.Join(tmp, "venv-ok")
	writeTestFile(t, filepath.Join(venvOK, "bin", "python"), []byte("#!/bin/sh\n"), 0o755)
	writeTestFile(
		t,
		filepath.Join(venvOK, "pyvenv.cfg"),
		[]byte("home = "+filepath.Join(sysRoot, "bin")+"\ninclude-system-site-packages = true\nversion = 3.12.4\n"),
		0o644,
	)

	venvDup := filepath.Join(tmp, "venv-dup")
	writeTestFile(t, filepath.Join(venvDup, "bin", "python"), []byte("#!/bin/sh\n"), 0o755)
	writeTestFile(
		t,
		filepath.Join(venvDup, "pyvenv.cfg"),
		[]byte("home = "+filepath.Join(sysRoot, "bin")+"\ninclude-system-site-packages = true\ninclude-system-site-packages = false\n"),
		0o644,
	)

	sys, _ := currentPlatform()
	env := detectEnv{
		home:     filepath.Join(tmp, "empty-home"),
		cwd:      filepath.Join(tmp, "empty-cwd"),
		system:   sys,
		getenv:   func(string) string { return "" },
		lookPath: func(string) string { return "" },
	}
	details := detectLocalEngines([]string{venvOK, venvDup}, env)
	cands := details["candidates"].([]map[string]any)
	if len(cands) != 1 || cands[0]["family"] != "mlx-lm" {
		t.Fatalf("expected only venvOK mlx-lm candidate, got %v", cands)
	}
}
