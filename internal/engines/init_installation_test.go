package engines

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/config"
)

func TestInitInstallationLlamaCppVenvAndStrata(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. llama-cpp symlink with cellar bin + sibling lib
	cellarBin := writeTestFile(t, filepath.Join(tmp, "cellar", "bin", "llama-server"), []byte("binary"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "cellar", "lib"), 0o755)
	llamaExe := cellarBin
	if runtime.GOOS != "windows" {
		llamaExe = filepath.Join(tmp, "bin", "llama-server")
		_ = os.MkdirAll(filepath.Dir(llamaExe), 0o755)
		if err := os.Symlink(cellarBin, llamaExe); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}
	outLlama := filepath.Join(tmp, "out", "llama-installation.json")
	res, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "llama-cpp",
		Executable: llamaExe,
		OutPath:    outLlama,
	})
	if err != nil {
		t.Fatalf("InitInstallation error: %v", err)
	}
	if res.ExitCode != 0 || res.Status != "prepared" || res.Completeness != "complete" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Details["definition"] != initDefinition || res.Details["family"] != "llama-cpp" || res.Details["model_requests_sent"] != 0 {
		t.Fatalf("unexpected details: %v", res.Details)
	}
	writtenPath := res.Details["out"].(string)
	raw, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if !strings.HasSuffix(string(raw), "\n") || !strings.Contains(string(raw), "\n  \"") {
		t.Fatalf("expected pretty-printed JSON with trailing newline, got:\n%s", string(raw))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(writtenPath)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 file mode, got %o", info.Mode().Perm())
		}
	}
	// Verify round-trip via Check --installation.
	chk, err := Check(ctx, CheckOptions{InstallationPath: writtenPath})
	if err != nil || chk.ExitCode != 0 || chk.Details["eligible"] != true {
		t.Fatalf("Check round-trip failed: err=%v res=%+v", err, chk)
	}

	// 2. mlx-lm venv: preserves symlink name bin/python instead of resolving to base python.
	basePy := writeTestFile(t, filepath.Join(tmp, "base-py", "python3.12"), []byte("#!/bin/sh\n"), 0o755)
	venvDir := filepath.Join(tmp, "mlx-venv")
	writeTestFile(t, filepath.Join(venvDir, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	venvPy := filepath.Join(venvDir, "bin", "python")
	_ = os.MkdirAll(filepath.Dir(venvPy), 0o755)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(basePy, venvPy); err != nil {
			t.Fatalf("symlink venv python: %v", err)
		}
	} else {
		writeTestFile(t, venvPy, []byte("py"), 0o755)
	}
	outMLX := filepath.Join(tmp, "out", "mlx-installation.json")
	mlxRes, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "mlx-lm",
		Executable: venvPy,
		OutPath:    outMLX,
	})
	if err != nil || mlxRes.ExitCode != 0 {
		t.Fatalf("mlx InitInstallation failed: err=%v res=%+v", err, mlxRes)
	}
	mlxInst := mlxRes.Details["installation"].(map[string]any)
	venvDirRes, _ := safeResolve(venvDir)
	wantPy := filepath.Join(venvDirRes, "bin", "python")
	if mlxInst["executable"] != wantPy {
		t.Fatalf("expected symlink name preserved %q, got %q", wantPy, mlxInst["executable"])
	}
	_, _, platErr := config.CheckFamilyPlatform("mlx-lm")
	wantVerified := platErr == nil
	if mlxRes.Details["verified"] != wantVerified {
		t.Fatalf("expected verified=%v, got %v", wantVerified, mlxRes.Details["verified"])
	}

	// 3. strata layout injects STRATA_COMPONENTS_DIR when q4_lite engine dir exists.
	strataRoot := filepath.Join(tmp, "strata-v0.2.26")
	strataPy, _ := makeTestStrataLayout(t, strataRoot)
	outStrata := filepath.Join(tmp, "out", "strata-installation.json")
	strataRes, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "strata",
		Executable: strataPy,
		OutPath:    outStrata,
		DataDir:    filepath.Join(strataRoot, "Strata-data"),
	})
	if err != nil || strataRes.ExitCode != 0 {
		t.Fatalf("strata InitInstallation failed: err=%v res=%+v", err, strataRes)
	}
	strataInst := strataRes.Details["installation"].(map[string]any)
	envMap := strataInst["environment"].(map[string]any)
	strataRootRes, _ := safeResolve(strataRoot)
	if envMap["STRATA_COMPONENTS_DIR"] != filepath.Join(strataRootRes, "components") {
		t.Fatalf("expected STRATA_COMPONENTS_DIR injected, got %v", envMap)
	}
	var diskDoc map[string]any
	diskBytes, _ := os.ReadFile(strataRes.Details["out"].(string))
	if err := json.Unmarshal(diskBytes, &diskDoc); err != nil {
		t.Fatalf("unmarshal written strata doc: %v", err)
	}
	if diskDoc["family"] != "strata" {
		t.Fatalf("unexpected written doc: %v", diskDoc)
	}
}

func TestInitInstallationRejectionsAndNoOverwrite(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	exe := writeTestFile(t, filepath.Join(tmp, "llama-server"), []byte("bin"), 0o755)

	// Existing regular file rejected with output_exists.
	existing := writeTestFile(t, filepath.Join(tmp, "exists.json"), []byte("{}"), 0o600)
	res, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "llama-cpp",
		Executable: exe,
		OutPath:    existing,
	})
	if err != nil || res.ExitCode != 2 || res.Status != "blocked" || len(res.Limitations) != 1 || res.Limitations[0] != "output_exists" {
		t.Fatalf("expected output_exists for regular file, got err=%v res=%+v", err, res)
	}

	// Dangling symlink at output path MUST also be rejected with output_exists (lstat check).
	if runtime.GOOS != "windows" {
		dangling := filepath.Join(tmp, "dangling.json")
		if err := os.Symlink(filepath.Join(tmp, "nonexistent-target.json"), dangling); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		res, err = InitInstallation(ctx, InitInstallationOptions{
			Family:     "llama-cpp",
			Executable: exe,
			OutPath:    dangling,
		})
		if err != nil || res.ExitCode != 2 || res.Limitations[0] != "output_exists" {
			t.Fatalf("expected output_exists for dangling symlink, got err=%v res=%+v", err, res)
		}
	}

	// Invalid family, relative path, non-strata data_dir, missing args.
	cases := []struct {
		name string
		opts InitInstallationOptions
		want string
	}{
		{
			name: "missing_required",
			opts: InitInstallationOptions{Family: "llama-cpp", Executable: exe},
			want: "invalid_input",
		},
		{
			name: "invalid_family",
			opts: InitInstallationOptions{Family: "lmstudio", Executable: exe, OutPath: filepath.Join(tmp, "a.json")},
			want: "local_engine_direct_family_invalid",
		},
		{
			name: "relative_executable",
			opts: InitInstallationOptions{Family: "llama-cpp", Executable: "relative/llama-server", OutPath: filepath.Join(tmp, "b.json")},
			want: "local_engine_absolute_path_required",
		},
		{
			name: "data_dir_non_strata",
			opts: InitInstallationOptions{Family: "llama-cpp", Executable: exe, OutPath: filepath.Join(tmp, "c.json"), DataDir: tmp},
			want: "local_engine_data_dir_polystrata_only",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := InitInstallation(ctx, tc.opts)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.ExitCode != 2 || got.Status != "blocked" || len(got.Limitations) != 1 || got.Limitations[0] != tc.want {
				t.Fatalf("got %+v, want blocked [%s]", got, tc.want)
			}
		})
	}
}

func TestInitInstallationSymlinkDotDot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink/.. fixture requires POSIX symlinks")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	releaseDir := filepath.Join(tmp, "release")
	releaseBin := filepath.Join(releaseDir, "bin")
	if err := os.MkdirAll(releaseBin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := writeTestFile(t, filepath.Join(releaseDir, "llama-server"), []byte("bin"), 0o755)
	activeLink := filepath.Join(tmp, "active")
	if err := os.Symlink(releaseBin, activeLink); err != nil {
		t.Fatalf("symlink active: %v", err)
	}
	releaseRes, _ := safeResolve(releaseDir)

	// 1. OutPath active/../inst.json must write to release/inst.json (NOT tmp/inst.json).
	outRaw := activeLink + "/../inst.json"
	res, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "llama-cpp",
		Executable: exe,
		OutPath:    outRaw,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("InitInstallation(active/../inst.json) failed: err=%v res=%+v", err, res)
	}
	wantOut := filepath.Join(releaseRes, "inst.json")
	if res.Details["out"] != wantOut {
		t.Fatalf("details.out = %q, want %q", res.Details["out"], wantOut)
	}
	if !isRegularFile(wantOut) {
		t.Fatalf("expected file at %q", wantOut)
	}
	if lexists(filepath.Join(tmp, "inst.json")) {
		t.Fatalf("must not write to collapsed root %q", filepath.Join(tmp, "inst.json"))
	}

	// Duplicate write via active/../inst.json must return output_exists.
	dup, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "llama-cpp",
		Executable: exe,
		OutPath:    outRaw,
	})
	if err != nil || dup.ExitCode != 2 || len(dup.Limitations) != 1 || dup.Limitations[0] != "output_exists" {
		t.Fatalf("expected output_exists for duplicate active/../inst.json, got err=%v res=%+v", err, dup)
	}

	// 2. Non-existent subdir under symlink/..: active/../subdir/inst.json -> release/subdir/inst.json.
	subRaw := activeLink + "/../subdir/inst.json"
	subRes, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "llama-cpp",
		Executable: exe,
		OutPath:    subRaw,
	})
	if err != nil || subRes.ExitCode != 0 {
		t.Fatalf("InitInstallation(active/../subdir/inst.json) failed: err=%v res=%+v", err, subRes)
	}
	wantSubOut := filepath.Join(releaseRes, "subdir", "inst.json")
	if subRes.Details["out"] != wantSubOut || !isRegularFile(wantSubOut) {
		t.Fatalf("expected written file at %q, got %v", wantSubOut, subRes.Details["out"])
	}
	if lexists(filepath.Join(tmp, "subdir")) {
		t.Fatalf("must not create collapsed subdir at %q", filepath.Join(tmp, "subdir"))
	}

	// 3. Executable via symlink/.. for Python venv family preserves symlink leaf & resolves active/.. -> release.
	basePy := writeTestFile(t, filepath.Join(tmp, "base-py", "python3.12"), []byte("#!/bin/sh\n"), 0o755)
	venvDir := filepath.Join(releaseDir, "mlx-venv")
	writeTestFile(t, filepath.Join(venvDir, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	venvPy := filepath.Join(venvDir, "bin", "python3")
	_ = os.MkdirAll(filepath.Dir(venvPy), 0o755)
	if err := os.Symlink(basePy, venvPy); err != nil {
		t.Fatalf("symlink venvPy: %v", err)
	}
	venvExeRaw := activeLink + "/../mlx-venv/bin/python3"
	mlxOut := filepath.Join(tmp, "mlx-symlink-dotdot.json")
	mlxRes, err := InitInstallation(ctx, InitInstallationOptions{
		Family:     "mlx-lm",
		Executable: venvExeRaw,
		OutPath:    mlxOut,
	})
	if err != nil || mlxRes.ExitCode != 0 {
		t.Fatalf("InitInstallation(mlx-lm via active/..) failed: err=%v res=%+v", err, mlxRes)
	}
	inst := mlxRes.Details["installation"].(map[string]any)
	venvRes, _ := safeResolve(venvDir)
	wantPy := filepath.Join(venvRes, "bin", "python3")
	if inst["executable"] != wantPy {
		t.Fatalf("executable = %q, want %q", inst["executable"], wantPy)
	}
	if inst["working_directory"] != filepath.Join(venvRes, "bin") {
		t.Fatalf("working_directory = %q, want %q", inst["working_directory"], filepath.Join(venvRes, "bin"))
	}
}
