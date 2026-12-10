package engines

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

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
	details, err := detectLocalEngines(context.Background(), []string{
		llamaLink,
		mlxVenv,
		brewOMLXScript,
		filepath.Join(tmp, "Applications", "oMLX.app"),
		deferredScript,
		polyRoot,
		strataRoot,
	}, env)
	if err != nil {
		t.Fatalf("detectLocalEngines: %v", err)
	}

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
	details, err := detectLocalEngines(context.Background(), []string{venvOK, venvDup}, env)
	if err != nil {
		t.Fatalf("detectLocalEngines: %v", err)
	}
	cands := details["candidates"].([]map[string]any)
	if len(cands) != 1 || cands[0]["family"] != "mlx-lm" {
		t.Fatalf("expected only venvOK mlx-lm candidate, got %v", cands)
	}
}

func TestSplitParentBaseRaw(t *testing.T) {
	cases := []struct{ in, wantParent, wantBase string }{
		{"/tmp/x/active/../foo.json", "/tmp/x/active/..", "foo.json"},
		{"/tmp/x/active/../foo.json///", "/tmp/x/active/..", "foo.json"},
		{"/tmp/x/active/..///foo.json", "/tmp/x/active/..", "foo.json"},
		{"/tmp/dist/.venv/bin/./python", "/tmp/dist/.venv/bin", "python"},
		{"/tmp/dist/.venv/bin/././python", "/tmp/dist/.venv/bin", "python"},
		{"/./foo.json", "/", "foo.json"},
		{"./foo.json", ".", "foo.json"},
		{"/tmp/dir/.", "/tmp/dir", "."},
		{"/foo.json", "/", "foo.json"},
		{"/", "/", ""},
		{"foo.json", ".", "foo.json"},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			struct{ in, wantParent, wantBase string }{`C:\x\active\..\foo.json`, `C:\x\active\..`, "foo.json"},
			struct{ in, wantParent, wantBase string }{`C:\x\active\..\foo.json\\`, `C:\x\active\..`, "foo.json"},
		)
	} else {
		cases = append(cases,
			struct{ in, wantParent, wantBase string }{`lab\run.json`, ".", `lab\run.json`},
			struct{ in, wantParent, wantBase string }{`/tmp/lab\run.json`, "/tmp", `lab\run.json`},
		)
	}
	for _, tc := range cases {
		if p, b := splitParentBaseRaw(tc.in); p != tc.wantParent || b != tc.wantBase {
			t.Errorf("splitParentBaseRaw(%q) = (%q, %q), want (%q, %q)", tc.in, p, b, tc.wantParent, tc.wantBase)
		}
	}
}

func TestChildDirsHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	_ = os.Mkdir(filepath.Join(dir, "sub-a"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "file-a"), []byte("x"), 0o600)
	if got := childDirs(context.Background(), dir, "", true); len(got) != 1 || filepath.Base(got[0]) != "sub-a" {
		t.Fatalf("expected [sub-a], got %v", got)
	}
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := childDirs(cCtx, dir, "", true); len(got) != 0 {
		t.Fatalf("expected nil/empty childDirs on cancelled ctx, got %v", got)
	}
}

func TestDetectSymlinkDotDotPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink/.. fixture requires POSIX symlinks")
	}
	tmp := t.TempDir()
	releaseDir := filepath.Join(tmp, "release")
	releaseBin := filepath.Join(releaseDir, "bin")
	_ = os.MkdirAll(releaseBin, 0o755)
	llamaPath := writeTestFile(t, filepath.Join(releaseDir, "llama-server"), []byte("#!/bin/sh\n"), 0o755)
	llamaRes, _ := safeResolve(llamaPath)
	activeLink := filepath.Join(tmp, "active")
	if err := os.Symlink(releaseBin, activeLink); err != nil {
		t.Fatalf("symlink active: %v", err)
	}

	polyRoot := filepath.Join(tmp, "poly-release")
	makeTestPolystrataLayout(t, polyRoot)
	polyOther := filepath.Join(polyRoot, "other")
	_ = os.MkdirAll(polyOther, 0o755)
	polyActive := filepath.Join(tmp, "poly-active")
	if err := os.Symlink(polyOther, polyActive); err != nil {
		t.Fatalf("symlink poly-active: %v", err)
	}

	// Preserve ".." verbatim (do not use filepath.Join).
	extraLlamaRaw := activeLink + "/../llama-server"
	extraDirRaw := activeLink + "/.."
	extraPolyRaw := polyActive + "/../serve/server.py"

	sys, _ := currentPlatform()
	env := detectEnv{
		home: filepath.Join(tmp, "empty-home"), cwd: filepath.Join(tmp, "empty-cwd"),
		system: sys, getenv: func(string) string { return "" }, lookPath: func(string) string { return "" },
	}
	for name, tc := range map[string]struct{ extra, wantFam, wantExe string }{
		"file_symlink_dotdot":       {extraLlamaRaw, "llama-cpp", llamaRes},
		"dir_symlink_dotdot":        {extraDirRaw, "llama-cpp", llamaRes},
		"polystrata_symlink_dotdot": {extraPolyRaw, "polystrata", ""},
	} {
		t.Run(name, func(t *testing.T) {
			details, err := detectLocalEngines(context.Background(), []string{tc.extra}, env)
			if err != nil {
				t.Fatalf("detectLocalEngines: %v", err)
			}
			cands := details["candidates"].([]map[string]any)
			if len(cands) == 0 || cands[0]["family"] != tc.wantFam || (tc.wantExe != "" && cands[0]["executable"] != tc.wantExe) {
				t.Fatalf("unexpected candidates for %q: %v", tc.extra, cands)
			}
		})
	}

	res, err := Detect(context.Background(), DetectOptions{ExtraPaths: []string{extraLlamaRaw}})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Detect failed: err=%v res=%+v", err, res)
	}
	found := false
	for _, c := range res.Details["candidates"].([]map[string]any) {
		if c["family"] == "llama-cpp" && c["executable"] == llamaRes {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Detect did not find %q via %q", llamaRes, extraLlamaRaw)
	}
}

func TestDetectMidScanCancellation(t *testing.T) {
	tmp := t.TempDir()
	extraDirs := make([]string, 256)
	for i := range extraDirs {
		d := filepath.Join(tmp, fmt.Sprintf("extra-%03d", i))
		_ = os.MkdirAll(filepath.Join(d, "sub"), 0o755)
		extraDirs[i] = d
	}

	sys, _ := currentPlatform()
	for _, phase := range []string{"lookPath", "VIRTUAL_ENV", "POLYSTRATA_ROOT"} {
		t.Run("phase_"+phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			env := detectEnv{
				home: filepath.Join(tmp, "h"), cwd: filepath.Join(tmp, "c"), system: sys,
				getenv: func(k string) string {
					if k == phase {
						cancel()
					}
					return ""
				},
				lookPath: func(string) string {
					if phase == "lookPath" {
						cancel()
					}
					return ""
				},
			}
			if _, err := detectLocalEngines(ctx, extraDirs[:8], env); err == nil || ctx.Err() == nil {
				t.Fatalf("expected cancellation error in phase %s, got err=%v", phase, err)
			}
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Microsecond)
	defer cancel()
	res, err := Detect(ctx, DetectOptions{ExtraPaths: extraDirs})
	if err != nil {
		t.Fatalf("Detect unexpected err: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatalf("expected 100us deadline to expire during 256-dir scan")
	}
	if res.ExitCode != 130 || res.Status != "interrupted" || res.Completeness != "incomplete" ||
		len(res.Limitations) != 1 || res.Limitations[0] != "cancelled" {
		t.Fatalf("expected cancelled result when ctx.Err()!=nil, got %+v", res)
	}
}
