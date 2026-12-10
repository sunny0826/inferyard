package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestW4aProbeAndSingleRunLiveParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	lockDir := filepath.Join(tmp, "locks")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": lockDir,
		"INFERYARD_STDERR_EVENTS": "1",
	})
	modelPath, tmplPath, bundlePath, _ := w4aWriteLiveAssets(t, tmp)
	srv1 := w4aStartFakeServer(t, tmp, modelPath, "", "")
	cfgPath, _ := w4aWriteLivePrismConfig(t, tmp, "live.toml", modelPath, tmplPath, bundlePath, filepath.Join(tmp, "runs"), srv1)

	// 1. Go CLI `probe` -> exit 0, live stderr events, verified by BOTH Go & Python `verify`.
	pCode, pOut, pErr := runCLI(t, root, env, goBin, "probe", "--config", cfgPath)
	if pCode != 0 {
		t.Fatalf("go probe exit=%d stderr=%s stdout=%s", pCode, pErr, pOut)
	}
	if !strings.Contains(string(pErr), evidence.EventStderrPrefix) {
		t.Errorf("probe missing stderr live events: %q", pErr)
	}
	var probeDoc struct {
		Command      string         `json:"command"`
		Status       string         `json:"status"`
		Completeness string         `json:"completeness"`
		RunID        *string        `json:"run_id"`
		EvidenceDir  *string        `json:"evidence_dir"`
		Limitations  []string       `json:"limitations"`
		Details      map[string]any `json:"details"`
	}
	if err := json.Unmarshal(pOut, &probeDoc); err != nil {
		t.Fatalf("probe invalid JSON: %v\n%s", err, pOut)
	}
	if probeDoc.Command != "probe" || probeDoc.Status != "finished" || probeDoc.RunID == nil || probeDoc.EvidenceDir == nil {
		t.Fatalf("unexpected probe envelope: %s", pOut)
	}
	assertW4aVerifyBoth(t, root, goBin, env, *probeDoc.EvidenceDir, "verified")

	// 2. Go CLI `run --config` -> exit 0, complete, live stderr events, verified by Go & Python `verify`.
	rCode, rOut, rErr := runCLI(t, root, env, goBin, "run", "--config", cfgPath)
	if rCode != 0 {
		t.Fatalf("go run --config exit=%d stderr=%s stdout=%s", rCode, rErr, rOut)
	}
	if !strings.Contains(string(rErr), evidence.EventStderrPrefix) {
		t.Errorf("run --config missing stderr live events: %q", rErr)
	}
	var runDoc struct {
		Command      string         `json:"command"`
		Status       string         `json:"status"`
		Completeness string         `json:"completeness"`
		RunID        *string        `json:"run_id"`
		EvidenceDir  *string        `json:"evidence_dir"`
		Limitations  []string       `json:"limitations"`
		Details      map[string]any `json:"details"`
	}
	if err := json.Unmarshal(rOut, &runDoc); err != nil {
		t.Fatalf("run invalid JSON: %v\n%s", err, rOut)
	}
	if runDoc.Command != "run" || runDoc.Status != "finished" || runDoc.Completeness != "complete" || runDoc.EvidenceDir == nil || len(runDoc.Limitations) != 0 {
		t.Fatalf("unexpected run envelope: %s", rOut)
	}
	assertW4aVerifyBoth(t, root, goBin, env, *runDoc.EvidenceDir, "verified")

	// 3. Stop srv1, start srv2, and verify `run --rerun-from` passes BOTH Go & Python `verify`.
	srv1.stop()
	srv2 := w4aStartFakeServer(t, tmp, modelPath, "", "")
	rrCode, rrOut, rrErr := runCLI(t, root, env, goBin,
		"run", "--rerun-from", *runDoc.EvidenceDir,
		"--endpoint-url", srv2.url, "--server-pid", strconv.Itoa(srv2.pid),
		"--output-root", filepath.Join(tmp, "rerun-out"),
	)
	if rrCode != 0 {
		t.Fatalf("go rerun exit=%d stderr=%s stdout=%s", rrCode, rrErr, rrOut)
	}
	var rrDoc struct {
		Status       string  `json:"status"`
		Completeness string  `json:"completeness"`
		EvidenceDir  *string `json:"evidence_dir"`
	}
	if err := json.Unmarshal(rrOut, &rrDoc); err != nil || rrDoc.Status != "finished" || rrDoc.Completeness != "complete" || rrDoc.EvidenceDir == nil {
		t.Fatalf("unexpected rerun envelope: %s", rrOut)
	}
	assertW4aVerifyBoth(t, root, goBin, env, *rrDoc.EvidenceDir, "verified")
}

func TestW4aBatchPlanHandoffAndResumeParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("live POSIX SIGINT interruption test runs on Unix")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	lockDir := filepath.Join(tmp, "locks")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": lockDir,
		"INFERYARD_STDERR_EVENTS": "1",
	})
	srcDir := filepath.Join(tmp, "plan-src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	modelPath, tmplPath, bundlePath, bundleSHA := w4aWriteLiveAssets(t, srcDir)
	srvA := w4aStartFakeServer(t, tmp, modelPath, "", "")
	_, cfgASHA := w4aWriteLivePrismConfig(t, srcDir, "wl_a.toml", modelPath, tmplPath, bundlePath, filepath.Join(tmp, "raw-a"), srvA)

	exp := map[string]any{
		"schema_version": int64(3), "experiment_id": "exp-w4a-batch", "name": "W4a Batch Handoff",
		"definition_versions": map[string]any{"measurement": "phase2.v1", "scoring": "phase2.v3", "comparison": "phase2.v1"},
		"execution": map[string]any{
			"concurrency": int64(1), "automatic_retries": int64(0), "order": "fixed",
			"seed": nil, "service_transition": "operator_verified",
		},
		"comparison": map[string]any{"mode": "side-by-side", "factor": nil},
		"budget": map[string]any{
			"max_requests": int64(10), "max_wall_seconds": int64(6000),
			"min_disk_bytes": int64(5 << 30), "min_available_memory_bytes": int64(1 << 30),
		},
		"workloads": []any{
			map[string]any{
				"workload_id": "wl-a", "purpose": "quality",
				"config": map[string]any{"path": "wl_a.toml", "sha256": cfgASHA},
				"bundle": map[string]any{"path": "bundle.json", "sha256": bundleSHA},
				"protocol": map[string]any{"kind": "fixed", "case_ids": []any{"math-01", "math-02"}},
				"repeats": int64(1), "timeout_seconds": int64(30), "overhead_budget_seconds": int64(200),
				"input_target_tokens": nil, "output_budget_tokens": int64(64),
			},
			map[string]any{
				"workload_id": "wl-b", "purpose": "quality",
				"config": map[string]any{"path": "wl_a.toml", "sha256": cfgASHA},
				"bundle": map[string]any{"path": "bundle.json", "sha256": bundleSHA},
				"protocol": map[string]any{"kind": "fixed", "case_ids": []any{"math-01", "math-02"}},
				"repeats": int64(1), "timeout_seconds": int64(30), "overhead_budget_seconds": int64(200),
				"input_target_tokens": nil, "output_budget_tokens": int64(64),
			},
		},
	}
	expRaw, _ := canonicaljson.MarshalCompact(exp)
	expPath := filepath.Join(srcDir, "experiment.json")
	if err := os.WriteFile(expPath, expRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	planDir := filepath.Join(tmp, "frozen-batch-plan")
	if code, out, errOut := runCLI(t, root, env, goBin, "plan", "--experiment", expPath, "--out", planDir); code != 0 {
		t.Fatalf("freeze batch plan exit=%d stderr=%s stdout=%s", code, errOut, out)
	}

	// Step 1: `run --plan` completes wl-a and stops with exit 3 awaiting_handoff.
	batchOut := filepath.Join(tmp, "batch-out")
	code1, out1, err1 := runCLI(t, root, env, goBin, "run", "--plan", planDir, "--output-root", batchOut)
	if code1 != 3 {
		t.Fatalf("batch step1 exit=%d want 3; stderr=%s stdout=%s", code1, err1, out1)
	}
	if !strings.Contains(string(err1), "batch_trial_sealed") || !strings.Contains(string(err1), "trial 1:") {
		t.Errorf("batch step1 missing live event or trial stderr line: %q", err1)
	}
	var doc1 struct {
		Status       string         `json:"status"`
		Completeness string         `json:"completeness"`
		Details      map[string]any `json:"details"`
	}
	if err := json.Unmarshal(out1, &doc1); err != nil || doc1.Status != "awaiting_handoff" || doc1.Completeness != "incomplete" {
		t.Fatalf("unexpected step1 envelope: %s", out1)
	}

	// Step 2: Stop srvA, start srvB stalling once on case 1 ("计算1+1米"), interrupt via SIGINT -> exit 130.
	srvA.stop()
	stallMarker := filepath.Join(tmp, "stalled.marker")
	srvB := w4aStartFakeServer(t, tmp, modelPath, "计算1+1米", stallMarker)
	cmd2 := exec.Command(goBin, "run", "--plan", planDir, "--output-root", batchOut,
		"--workload", "wl-b", "--endpoint-url", srvB.url, "--server-pid", strconv.Itoa(srvB.pid),
		"--handoff-note", "handoff to wl-b",
	)
	cmd2.Dir, cmd2.Env = root, env
	var out2, err2 strings.Builder
	cmd2.Stdout, cmd2.Stderr = &out2, &err2
	if err := cmd2.Start(); err != nil {
		t.Fatalf("start step2: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stallMarker); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(stallMarker); err != nil {
		_ = cmd2.Process.Kill()
		_ = cmd2.Wait()
		t.Fatalf("step2 never reached stall point; stderr=%s stdout=%s", err2.String(), out2.String())
	}
	if err := cmd2.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("signal interrupt: %v", err)
	}
	waitErr := cmd2.Wait()
	code2 := 0
	if ee, ok := waitErr.(*exec.ExitError); ok {
		code2 = ee.ExitCode()
	} else if waitErr != nil {
		t.Fatalf("step2 wait: %v", waitErr)
	}
	if code2 != 130 {
		t.Fatalf("step2 exit=%d want 130; stderr=%s stdout=%s", code2, err2.String(), out2.String())
	}
	var doc2 struct {
		Status  string `json:"status"`
		Details struct {
			Runs []string `json:"runs"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(out2.String()), &doc2); err != nil || doc2.Status != "interrupted" || len(doc2.Details.Runs) != 2 {
		t.Fatalf("unexpected step2 envelope: %s", out2.String())
	}
	interruptedRun := doc2.Details.Runs[1]

	// Step 2b: `run --plan` without resume returns exit 3 resume_required.
	codeReq, outReq, errReq := runCLI(t, root, env, goBin, "run", "--plan", planDir, "--output-root", batchOut)
	if codeReq != 3 || !strings.Contains(string(outReq), `"resume_required"`) {
		t.Fatalf("expected exit 3 resume_required, got code=%d stderr=%s stdout=%s", codeReq, errReq, outReq)
	}

	// Step 3: `resume --from-run` finishes remaining case on live srvB -> exit 0 finished!
	code3, out3, err3 := runCLI(t, root, env, goBin, "resume", "--from-run", interruptedRun)
	if code3 != 0 {
		t.Fatalf("resume exit=%d stderr=%s stdout=%s", code3, err3, out3)
	}
	var doc3 struct {
		Command      string   `json:"command"`
		Status       string   `json:"status"`
		Completeness string   `json:"completeness"`
		Limitations  []string `json:"limitations"`
		Details      struct {
			NextTrial any      `json:"next_trial"`
			Runs      []string `json:"runs"`
		} `json:"details"`
	}
	if err := json.Unmarshal(out3, &doc3); err != nil || doc3.Command != "resume" || doc3.Status != "finished" ||
		doc3.Completeness != "incomplete" || doc3.Details.NextTrial != nil || len(doc3.Details.Runs) != 3 ||
		len(doc3.Limitations) != 1 || doc3.Limitations[0] != "experiment_incomplete" {
		t.Fatalf("unexpected resume envelope: %s", out3)
	}
	for _, rdir := range doc3.Details.Runs {
		assertW4aVerifyBoth(t, root, goBin, env, rdir, "verified")
	}
	assertW4aVerifyBoth(t, root, goBin, env, batchOut, "verified")
}
