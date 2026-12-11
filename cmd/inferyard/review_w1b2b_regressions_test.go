package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func copyDirTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		_, cpErr := io.Copy(out, in)
		closeErr := out.Close()
		if cpErr != nil {
			return cpErr
		}
		return closeErr
	})
	if err != nil {
		t.Fatalf("copyDirTree(%s -> %s): %v", src, dst, err)
	}
}

func TestW1b2bReviewTrailingSpacePathPreservation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows disallows trailing spaces in directory names")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "INFERYARD_NO_DAEMON=1")

	fixtures := filepath.Join(root, "internal", "reporting", "testdata")
	tmp := canonicalTempDir(t)
	trialPlain := filepath.Join(tmp, "trial")
	trialSpace := filepath.Join(tmp, "trial ")
	copyDirTree(t, filepath.Join(fixtures, "sealed_run"), trialPlain)
	copyDirTree(t, filepath.Join(fixtures, "sealed_run_b"), trialSpace)

	// Read expected run_id from sealed_run_b manifest.json so we confirm trialSpace (not trialPlain) was loaded.
	manRaw, err := os.ReadFile(filepath.Join(trialSpace, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manDoc struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(manRaw, &manDoc); err != nil || manDoc.RunID == "" {
		t.Fatalf("parse sealed_run_b manifest: %v", err)
	}

	goOutDir := filepath.Join(tmp, "go comparison ")
	goCode, goStdout, goStderr := runCLI(t, root, env, goBin,
		"compare", "--left", trialSpace, "--right", filepath.Join(fixtures, "sealed_run"), "--out", goOutDir)
	if goCode != 0 {
		t.Fatalf("compare exit=%d stderr=%q stdout=%s", goCode, goStderr, goStdout)
	}

	var goDoc map[string]any
	if err := json.Unmarshal(goStdout, &goDoc); err != nil {
		t.Fatalf("decode go stdout: %v", err)
	}
	goRuns := goDoc["details"].(map[string]any)["source_runs"].([]any)
	if gotID := goRuns[0].(map[string]any)["run_id"]; gotID != manDoc.RunID {
		t.Fatalf("source_runs[0].run_id=%v want %q (trimmed trailing space?)", gotID, manDoc.RunID)
	}
	if goDoc["evidence_dir"] != goOutDir && filepath.Base(goDoc["evidence_dir"].(string)) != "go comparison " {
		t.Fatalf("go evidence_dir trimmed trailing space: %v", goDoc["evidence_dir"])
	}
	if _, err := os.Stat(filepath.Join(goOutDir, "comparison.json")); err != nil {
		t.Fatalf("expected comparison.json under trailing-space dir %q: %v", goOutDir, err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "go comparison")); !os.IsNotExist(err) {
		t.Fatalf("unexpected trimmed output dir created: %v", err)
	}
	// Verify round-trip on trailing-space comparison directory.
	vCode, vOut, vErr := runCLI(t, root, env, goBin, "verify", "--path", goOutDir)
	if vCode != 0 {
		t.Fatalf("verify trailing-space comparison failed (%d): %s\n%s", vCode, vErr, vOut)
	}
}
