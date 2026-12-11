package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"inferyard/internal/hostlock"
	rt "inferyard/internal/runtime"
	"inferyard/studio/internal/remote"
)

func TestReportExportPureGoSingleSealedRunAndClassifications(t *testing.T) {
	t.Setenv("PATH", "")
	h, _, peer := startNativeAgentForTest(t, "")

	fix := setupFakePrismRunFixture(t, filepath.Join(h.stateDir, "jobs", "seed-single"))
	res := rt.ExecuteSingleRun(context.Background(), fix.runOptions())
	if res.ExitCode != 0 || res.EvidenceDir == nil {
		t.Fatalf("seed ExecuteSingleRun failed: %+v", res)
	}
	runDir := *res.EvidenceDir

	// 1. Export sealed single run directly via run_path with zero Python.
	var exported struct {
		Path               string         `json:"path"`
		Report             map[string]any `json:"report"`
		VerifiedFromRaw    bool           `json:"verified_from_raw"`
		Verification       string         `json:"verification"`
		RemoteRunPaths     []string       `json:"remote_run_paths"`
		ResumableRunPaths  []string       `json:"resumable_run_paths"`
		RerunnableRunPaths []string       `json:"rerunnable_run_paths"`
	}
	if err := peer.Call(context.Background(), remote.MethodReportExport, map[string]any{
		"run_path": runDir,
	}, &exported); err != nil {
		t.Fatalf("report.export run_path: %v", err)
	}
	if !exported.VerifiedFromRaw || exported.Verification != "raw_evidence" {
		t.Fatalf("expected raw_evidence verification, got %+v", exported)
	}
	if !isPlainRegularFile(exported.Path) {
		t.Fatalf("expected studio.json written at %q", exported.Path)
	}
	if !slices.Contains(exported.RerunnableRunPaths, resolvePathLikePython(runDir)) {
		t.Fatalf("expected sealed single run in rerunnable_run_paths, got %v", exported.RerunnableRunPaths)
	}
	if len(exported.ResumableRunPaths) != 0 {
		t.Fatalf("expected empty resumable_run_paths, got %v", exported.ResumableRunPaths)
	}

	// 2. Re-export existing studio.json into another allowed reports output dir.
	copyOut := filepath.Join(h.stateDir, "reports", "copied-export")
	var copied map[string]any
	if err := peer.Call(context.Background(), remote.MethodReportExport, map[string]any{
		"report_path": filepath.Dir(exported.Path),
		"out":         copyOut,
	}, &copied); err != nil {
		t.Fatalf("report.export copy existing: %v", err)
	}
	if !isPlainRegularFile(filepath.Join(copyOut, "studio.json")) {
		t.Fatal("expected copied studio.json written")
	}
	if copied["verified_from_raw"] != false || copied["verification"] != "schema_only" {
		t.Fatalf("expected schema_only on existing report copy, got %+v", copied)
	}

	// 3. Resolution via report_id backed by jobs/<id>/job.json (from_job_records=true).
	jobDir := filepath.Join(h.stateDir, "jobs", "job-export-id")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	jobDoc := map[string]any{"job_id": "job-export-id", "state": "done", "evidence_dir": runDir}
	if err := writeAtomicPrivateJSON(filepath.Join(jobDir, "job.json"), jobDoc); err != nil {
		t.Fatal(err)
	}
	var byJobID map[string]any
	if err := peer.Call(context.Background(), remote.MethodReportExport, map[string]any{
		"report_id": "job-export-id",
	}, &byJobID); err != nil {
		t.Fatalf("report.export via job report_id: %v", err)
	}
	if byJobID["verified_from_raw"] != true {
		t.Fatalf("expected verified_from_raw=true via job record, got %+v", byJobID)
	}
}

func TestReportExportPureGoBatchResumableClassification(t *testing.T) {
	t.Setenv("PATH", "")
	h, _, peer := startNativeAgentForTest(t, "")

	fix := setupFakePrismRunFixture(t, filepath.Join(h.stateDir, "jobs", "seed-batch"))
	planPath := createFrozenTestPlan(t, fix, filepath.Join(fix.dir, "plan"))
	batchOut := filepath.Join(h.stateDir, "jobs", "seed-batch", "batch-out")

	// Cancel right after the first formal case completes so math-02 remains not_executed.
	batchCtx, batchCancel := context.WithCancel(context.Background())
	fix.server.afterChat = func(prompt string) {
		if prompt == "计算1+1米" {
			batchCancel()
		}
	}
	batchRes := rt.ExecuteBatchRun(batchCtx, rt.BatchRunOptions{
		PlanDir:        planPath,
		OutputRoot:     batchOut,
		LockPath:       filepath.Join(fix.lockDir, hostlock.LockFileName),
		StatePath:      filepath.Join(fix.lockDir, hostlock.StateFileName),
		PreflightFn:    fix.mockPreflight(),
		SamplerFactory: fix.mockSampler,
		EnvironmentFn:  fix.mockEnv,
	})
	if batchRes.ExitCode != 130 {
		t.Fatalf("expected interrupted batch exit 130, got %+v", batchRes)
	}
	runDirs := iterJobRunDirs(filepath.Join(batchOut, "runs"), 0)
	if len(runDirs) != 1 {
		t.Fatalf("expected 1 interrupted batch run dir, got %v", runDirs)
	}

	var exported struct {
		VerifiedFromRaw   bool     `json:"verified_from_raw"`
		ResumableRunPaths []string `json:"resumable_run_paths"`
	}
	if err := peer.Call(context.Background(), remote.MethodReportExport, map[string]any{
		"run_path": runDirs[0],
	}, &exported); err != nil {
		t.Fatalf("report.export interrupted batch run: %v", err)
	}
	if !exported.VerifiedFromRaw {
		t.Fatal("expected verified_from_raw=true")
	}
	if !slices.Contains(exported.ResumableRunPaths, resolvePathLikePython(runDirs[0])) {
		t.Fatalf("expected interrupted batch run in resumable_run_paths, got %v", exported.ResumableRunPaths)
	}
}

func TestReportExportPureGoPathContainmentAndErrors(t *testing.T) {
	t.Setenv("PATH", "")
	h, _, peer := startNativeAgentForTest(t, "")
	outsideDir := t.TempDir()

	assertRPCError := func(name string, params map[string]any, wantCode, wantMsg string) {
		t.Helper()
		var out map[string]any
		err := peer.Call(context.Background(), remote.MethodReportExport, params, &out)
		var rpcErr *remote.RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("%s: expected RPCError, got %v", name, err)
		}
		if rpcErr.Code != wantCode {
			t.Fatalf("%s: code=%q, want %q (msg=%q)", name, rpcErr.Code, wantCode, rpcErr.Message)
		}
		if wantMsg != "" && rpcErr.Message != wantMsg {
			t.Fatalf("%s: message=%q, want %q", name, rpcErr.Message, wantMsg)
		}
	}

	// Missing both run_path and report_path.
	assertRPCError("empty", map[string]any{}, "invalid_params", "exactly one run_path/run_paths or report_path is required")
	// Both run_path and report_path provided.
	assertRPCError("both", map[string]any{
		"run_path":    filepath.Join(h.stateDir, "jobs", "a"),
		"report_path": filepath.Join(h.stateDir, "reports", "b"),
	}, "invalid_params", "exactly one run_path/run_paths or report_path is required")
	// Path traversal in report_id.
	assertRPCError("traversal_id", map[string]any{"report_id": "../escape"}, "invalid_params", "invalid report_id")
	// run_path outside allowed roots.
	assertRPCError("outside_run", map[string]any{"run_path": outsideDir}, "invalid_params", "run_path_outside_allowed_roots")
	// report_path outside allowed roots.
	assertRPCError("outside_report", map[string]any{"report_path": outsideDir}, "invalid_params", "report_path_outside_allowed_roots")
	// out outside allowed reports roots.
	repDir := filepath.Join(h.stateDir, "reports", "rep-ok")
	if err := os.MkdirAll(repDir, 0o700); err != nil {
		t.Fatal(err)
	}
	assertRPCError("outside_out", map[string]any{
		"report_path": repDir,
		"out":         filepath.Join(outsideDir, "escaped-out"),
	}, "invalid_params", "out_outside_allowed_roots")
	// Missing/unsealed run inside stateDir fails raw verification.
	missingRun := filepath.Join(h.stateDir, "jobs", "nonexistent-run")
	assertRPCError("missing_run", map[string]any{"run_path": missingRun}, "invalid_params", "raw evidence verification failed")
	// Missing studio.json under report_path fails cleanly.
	assertRPCError("missing_studio_json", map[string]any{"report_path": repDir}, "operation_failed", "")
	// Invalid JSON params rejected.
	var raw any
	if _, rpcErr := (&Agent{}).handleReportExport(context.Background(), json.RawMessage(`[]`)); rpcErr == nil || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for array params, got res=%v err=%v", raw, rpcErr)
	}
}
