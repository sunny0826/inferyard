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

func TestW1b2bReviewTrailingSpacePathPreservationParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows disallows trailing spaces in directory names")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")

	fixtures := filepath.Join(root, "internal", "reporting", "testdata")
	tmp := t.TempDir()
	trialPlain := filepath.Join(tmp, "trial")
	trialSpace := filepath.Join(tmp, "trial ")
	copyDirTree(t, filepath.Join(fixtures, "sealed_run"), trialPlain)
	copyDirTree(t, filepath.Join(fixtures, "sealed_run_b"), trialSpace)

	goOutDir := filepath.Join(tmp, "go comparison ")
	pyOutDir := filepath.Join(tmp, "py comparison ")

	goCode, goStdout, goStderr := runCLI(t, root, env, goBin,
		"compare", "--left", trialSpace, "--right", filepath.Join(fixtures, "sealed_run"), "--out", goOutDir)
	pyCode, pyStdout, pyStderr := runPyInferyard(t, root, env,
		"compare", "--left", trialSpace, "--right", filepath.Join(fixtures, "sealed_run"), "--out", pyOutDir)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("codes: go=%d (%q) py=%d (%q)", goCode, goStderr, pyCode, pyStderr)
	}

	var goDoc, pyDoc map[string]any
	if err := json.Unmarshal(goStdout, &goDoc); err != nil {
		t.Fatalf("decode go stdout: %v", err)
	}
	if err := json.Unmarshal(pyStdout, &pyDoc); err != nil {
		t.Fatalf("decode py stdout: %v", err)
	}
	goRuns := goDoc["details"].(map[string]any)["source_runs"].([]any)
	pyRuns := pyDoc["details"].(map[string]any)["source_runs"].([]any)
	if goRuns[0].(map[string]any)["run_id"] != pyRuns[0].(map[string]any)["run_id"] {
		t.Fatalf("source_runs[0].run_id mismatch: go=%v py=%v", goRuns[0], pyRuns[0])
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
	goDisk, err := os.ReadFile(filepath.Join(goOutDir, "comparison.json"))
	if err != nil {
		t.Fatal(err)
	}
	pyDisk, err := os.ReadFile(filepath.Join(pyOutDir, "comparison.json"))
	if err != nil {
		t.Fatal(err)
	}
	if canonicalizeJSON(t, "go disk", goDisk) != canonicalizeJSON(t, "py disk", pyDisk) {
		t.Fatalf("on-disk comparison.json mismatch")
	}
}
