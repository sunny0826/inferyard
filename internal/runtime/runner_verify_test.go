package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
)

func writeTestBatchPlanFromEnv(t *testing.T, env *prismTestEnv, repeatsA int64, twoWorkloads bool) string {
	t.Helper()
	srcDir := t.TempDir()
	cfgRaw, err := os.ReadFile(env.configPath)
	if err != nil {
		t.Fatal(err)
	}
	bndRaw, err := os.ReadFile(env.bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "config.json"), cfgRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "bundle.json"), bndRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfgSHA := evidence.SHA256Bytes(cfgRaw)
	bndSHA := evidence.SHA256Bytes(bndRaw)
	caseIDs := []any{"math-01", "math-02"}
	workloads := []any{
		map[string]any{
			"workload_id": "wl-a", "purpose": "quality",
			"config":   map[string]any{"path": "config.json", "sha256": cfgSHA},
			"bundle":   map[string]any{"path": "bundle.json", "sha256": bndSHA},
			"protocol": map[string]any{"kind": "fixed", "case_ids": caseIDs},
			"repeats":  repeatsA, "timeout_seconds": int64(30),
			"overhead_budget_seconds": int64(60), "input_target_tokens": nil, "output_budget_tokens": int64(64),
		},
	}
	if twoWorkloads {
		workloads = append(workloads, map[string]any{
			"workload_id": "wl-b", "purpose": "quality",
			"config":   map[string]any{"path": "config.json", "sha256": cfgSHA},
			"bundle":   map[string]any{"path": "bundle.json", "sha256": bndSHA},
			"protocol": map[string]any{"kind": "fixed", "case_ids": caseIDs},
			"repeats":  int64(1), "timeout_seconds": int64(30),
			"overhead_budget_seconds": int64(60), "input_target_tokens": nil, "output_budget_tokens": int64(64),
		})
	}
	exp := map[string]any{
		"schema_version": int64(3), "experiment_id": "exp-w4a-batch", "name": "W4a Batch Test",
		"definition_versions": map[string]any{"measurement": "phase2.v1", "scoring": "phase2.v3", "comparison": "phase2.v1"},
		"execution":           map[string]any{"concurrency": int64(1), "automatic_retries": int64(0), "order": "fixed", "seed": nil, "service_transition": "operator_verified"},
		"comparison":          map[string]any{"mode": "model", "factor": nil},
		"budget":              map[string]any{"max_requests": int64(50), "max_wall_seconds": int64(5000), "min_disk_bytes": int64(1024), "min_available_memory_bytes": int64(1024)},
		"workloads":           workloads,
	}
	expBytes, err := canonicaljson.MarshalCompact(exp)
	if err != nil {
		t.Fatal(err)
	}
	expPath := filepath.Join(srcDir, "experiment.json")
	if err := os.WriteFile(expPath, expBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	planDir := filepath.Join(t.TempDir(), "frozen-plan")
	if _, err := config.WritePlan(expPath, planDir, ""); err != nil {
		t.Fatalf("WritePlan: %v", err)
	}
	return planDir
}

func runPythonVerifyCLI(t *testing.T, targetPath string) map[string]any {
	t.Helper()
	root := repoRootForTest(t)
	cliDir := filepath.Join(root, "cli")
	var pyBin string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyBin = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyBin != "" {
		cmd = exec.Command(pyBin, "-B", "-m", "inferyard", "verify", "--path", targetPath)
	} else {
		cmd = exec.Command("uv", "run", "--frozen", "--project", cliDir, "python", "-B", "-m", "inferyard", "verify", "--path", targetPath)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python inferyard verify --path %s failed: %v\nstdout:\n%s\nstderr:\n%s", targetPath, err, stdout.String(), stderr.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("parse python verify output: %v\nraw:\n%s", err, stdout.String())
	}
	return payload
}

func verifyRunDirGoAndPython(t *testing.T, runDir string, checkStudioReport bool) *analysis.TrialData {
	t.Helper()
	reasons, err := evidence.VerifyManifest(runDir)
	if err != nil || len(reasons) != 0 {
		t.Fatalf("Go VerifyManifest(%s) err=%v reasons=%v", runDir, err, reasons)
	}
	td, err := analysis.ReadTrial(runDir, analysis.ReadTrialOptions{AllowUnsealed: false})
	if err != nil {
		t.Fatalf("Go ReadTrial(%s): %v", runDir, err)
	}
	if checkStudioReport {
		repDir := filepath.Join(t.TempDir(), "studio-report")
		if _, err := reporting.WriteStudioReportContext(context.Background(), []string{runDir}, repDir); err != nil {
			t.Fatalf("Go WriteStudioReportContext(%s): %v", runDir, err)
		}
		if _, err := os.Stat(filepath.Join(repDir, "studio.json")); err != nil {
			t.Fatalf("studio.json missing: %v", err)
		}
	}
	py := runPythonVerifyCLI(t, runDir)
	if asString(py["status"]) != "verified" {
		t.Fatalf("Python verify(%s) status=%v payload=%#v", runDir, py["status"], py)
	}
	return td
}
