package main

import (
	"os"
	"path/filepath"
	"testing"
)

func copyDirFiles(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(src, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, ent.Name()), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestW1b1ReportingCLICrossLanguageParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := os.Environ()
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}

	sealedA := filepath.Join(tmp, "sealed_a")
	sealedB := filepath.Join(tmp, "sealed_b")
	unsealed := filepath.Join(tmp, "unsealed")
	copyDirFiles(t, filepath.Join(root, "internal", "reporting", "testdata", "sealed_run"), sealedA)
	copyDirFiles(t, filepath.Join(root, "internal", "reporting", "testdata", "sealed_run_b"), sealedB)
	copyDirFiles(t, filepath.Join(root, "internal", "reporting", "testdata", "sealed_run"), unsealed)
	if err := os.Remove(filepath.Join(unsealed, "manifest.json")); err != nil {
		t.Fatal(err)
	}

	// 1. verify --path on sealed (exit 0) and unsealed (exit 3) runs.
	for _, tc := range []struct {
		name     string
		runPath  string
		wantCode int
	}{
		{name: "verify_sealed", runPath: sealedA, wantCode: 0},
		{name: "verify_unsealed", runPath: unsealed, wantCode: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"verify", "--path", tc.runPath}
			goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
			pyExe, pyArgs := pythonCLIArgs(root, args...)
			pyCode, pyOut, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
			if goCode != tc.wantCode || pyCode != tc.wantCode {
				t.Fatalf("codes: go=%d (%s) py=%d (%s) want=%d", goCode, goErr, pyCode, pyErr, tc.wantCode)
			}
			if canonicalizeJSON(t, "go "+tc.name, goOut) != canonicalizeJSON(t, "py "+tc.name, pyOut) {
				t.Errorf("%s mismatch:\nGO: %s\nPY: %s", tc.name, goOut, pyOut)
			}
		})
	}

	// 2. report --runs <A> <B> --out <dir> (envelope + studio.json byte-for-byte).
	t.Run("report_multi_run_parity", func(t *testing.T) {
		goOutDir := filepath.Join(tmp, "report-go")
		pyOutDir := filepath.Join(tmp, "report-py")
		goCode, goOut, goErr := runCLI(t, root, env, goBin, "report", "--runs", sealedA, sealedB, "--out", goOutDir)
		pyExe, pyArgs := pythonCLIArgs(root, "report", "--runs", sealedA, sealedB, "--out", pyOutDir)
		pyCode, pyOut, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("report codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
		}
		if goOut == nil || pyOut == nil {
			t.Fatal("empty stdout")
		}
		goStudio, err := os.ReadFile(filepath.Join(goOutDir, "studio.json"))
		if err != nil {
			t.Fatal(err)
		}
		pyStudio, err := os.ReadFile(filepath.Join(pyOutDir, "studio.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(goStudio) != string(pyStudio) {
			t.Errorf("studio.json byte mismatch:\nGO: %s\nPY: %s", goStudio, pyStudio)
		}
		// studio.json directory must be rejected by verify (exit 4, studio_report_not_verifiable).
		vCode, _, _ := runCLI(t, root, env, goBin, "verify", "--path", goOutDir)
		pyVExe, pyVArgs := pythonCLIArgs(root, "verify", "--path", pyOutDir)
		pyVCode, _, _ := runCLI(t, root, env, pyVExe, pyVArgs...)
		if vCode != 4 || pyVCode != 4 {
			t.Errorf("verify studio report codes: go=%d py=%d, want 4", vCode, pyVCode)
		}
	})

	// 3. rescore --run --out --scorer phase2.v2 --reason ... + cross-tool verify.
	t.Run("rescore_and_verify_parity", func(t *testing.T) {
		goOutDir := filepath.Join(tmp, "rescore-go")
		pyOutDir := filepath.Join(tmp, "rescore-py")
		goCode, _, goErr := runCLI(t, root, env, goBin, "rescore", "--run", sealedA, "--out", goOutDir, "--scorer", "phase2.v2", "--reason", "check v2 parity")
		pyExe, pyArgs := pythonCLIArgs(root, "rescore", "--run", sealedA, "--out", pyOutDir, "--scorer", "phase2.v2", "--reason", "check v2 parity")
		pyCode, _, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("rescore codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
		}
		for _, fname := range []string{"analysis.json", "rescore.json", "parent-analysis.json"} {
			gb, err := os.ReadFile(filepath.Join(goOutDir, fname))
			if err != nil {
				t.Fatal(err)
			}
			pb, err := os.ReadFile(filepath.Join(pyOutDir, fname))
			if err != nil {
				t.Fatal(err)
			}
			if string(gb) != string(pb) {
				t.Errorf("rescore %s byte mismatch", fname)
			}
		}
		// Verify Go-produced rescore with Python AND Python-produced rescore with Go!
		if code, _, stderr := runCLI(t, root, env, goBin, "verify", "--path", pyOutDir); code != 0 {
			t.Errorf("Go verify on Python rescore failed (%d): %s", code, stderr)
		}
		pyVExe, pyVArgs := pythonCLIArgs(root, "verify", "--path", goOutDir)
		if code, _, stderr := runCLI(t, root, env, pyVExe, pyVArgs...); code != 0 {
			t.Errorf("Python verify on Go rescore failed (%d): %s", code, stderr)
		}
	})

	// 4. export --run --out + cross-tool verify.
	t.Run("export_and_verify_parity", func(t *testing.T) {
		goOutDir := filepath.Join(tmp, "export-go")
		pyOutDir := filepath.Join(tmp, "export-py")
		goCode, _, goErr := runCLI(t, root, env, goBin, "export", "--run", sealedA, "--out", goOutDir)
		pyExe, pyArgs := pythonCLIArgs(root, "export", "--run", sealedA, "--out", pyOutDir)
		pyCode, _, pyErr := runCLI(t, root, env, pyExe, pyArgs...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("export codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
		}
		for _, fname := range []string{"analysis.json", "metrics.csv", "metrics.md", "export.json"} {
			gb, err := os.ReadFile(filepath.Join(goOutDir, fname))
			if err != nil {
				t.Fatal(err)
			}
			pb, err := os.ReadFile(filepath.Join(pyOutDir, fname))
			if err != nil {
				t.Fatal(err)
			}
			if string(gb) != string(pb) {
				t.Errorf("export %s byte mismatch:\nGO: %s\nPY: %s", fname, gb, pb)
			}
		}
		if code, _, stderr := runCLI(t, root, env, goBin, "verify", "--path", pyOutDir); code != 0 {
			t.Errorf("Go verify on Python export failed (%d): %s", code, stderr)
		}
		pyVExe, pyVArgs := pythonCLIArgs(root, "verify", "--path", goOutDir)
		if code, _, stderr := runCLI(t, root, env, pyVExe, pyVArgs...); code != 0 {
			t.Errorf("Python verify on Go export failed (%d): %s", code, stderr)
		}
	})

	// 5. Existing empty output dir is rejected with exit 4 (io_error), and run verify rejects source overrides (exit 2).
	t.Run("negative_existing_empty_out_and_run_source_overrides", func(t *testing.T) {
		emptyOut := filepath.Join(tmp, "existing-empty-dir")
		if err := os.MkdirAll(emptyOut, 0o700); err != nil {
			t.Fatal(err)
		}
		goCode, _, _ := runCLI(t, root, env, goBin, "report", "--runs", sealedA, "--out", emptyOut)
		pyExe, pyArgs := pythonCLIArgs(root, "report", "--runs", sealedA, "--out", emptyOut)
		pyCode, _, _ := runCLI(t, root, env, pyExe, pyArgs...)
		if goCode != 4 || pyCode != 4 {
			t.Errorf("existing empty out dir codes: go=%d py=%d, want 4", goCode, pyCode)
		}
		if entries, err := os.ReadDir(emptyOut); err != nil || len(entries) != 0 {
			t.Errorf("existing empty out dir should remain untouched, got entries=%d err=%v", len(entries), err)
		}
		for _, badVerify := range [][]string{
			{"verify", "--path", sealedA, "--source-run", sealedB},
			{"verify", "--path", sealedA, "--source-root", "/old=/new"},
		} {
			gCode, gOut, _ := runCLI(t, root, env, goBin, badVerify...)
			pExe, pArgs := pythonCLIArgs(root, badVerify...)
			pCode, pOut, _ := runCLI(t, root, env, pExe, pArgs...)
			if gCode != 2 || pCode != 2 {
				t.Errorf("%v codes: go=%d py=%d, want 2", badVerify, gCode, pCode)
			}
			if canonicalizeJSON(t, "go bad verify", gOut) != canonicalizeJSON(t, "py bad verify", pOut) {
				t.Errorf("%v JSON envelope mismatch:\nGO: %s\nPY: %s", badVerify, gOut, pOut)
			}
		}
	})

	// 6. --help returns 0 on all W1b-1 reporting subcommands.
	for _, helpArgs := range [][]string{
		{"verify", "--help"},
		{"report", "--help"},
		{"rescore", "--help"},
		{"export", "--help"},
	} {
		if code, _, stderr := runCLI(t, root, env, goBin, helpArgs...); code != 0 {
			t.Errorf("%v exit=%d, want 0; stderr=%s", helpArgs, code, stderr)
		}
	}
}
