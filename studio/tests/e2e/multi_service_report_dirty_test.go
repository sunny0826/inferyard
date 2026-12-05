package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"inferyard/studio/internal/core"
)

func waitManagedServiceState(t *testing.T, svc *core.Service, serviceID, wantState string, timeout time.Duration) core.EngineState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, ok := svc.ManagedService(serviceID)
		if wantState == "gone" {
			if !ok || st.State == "stopped" {
				return st
			}
		} else if ok && st.State == wantState {
			return st
		} else if ok && st.State == "failed" {
			t.Fatalf("service %s failed: %+v", serviceID, st.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
	st, _ := svc.ManagedService(serviceID)
	t.Fatalf("service %s did not reach %q (got %+v)", serviceID, wantState, st)
	return core.EngineState{}
}

func assertEndpointHTTP(t *testing.T, endpoint string, wantAlive bool) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(endpoint + "/v1/models")
	if wantAlive {
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("expected %s alive, err=%v resp=%v", endpoint, err, resp)
		}
		_ = resp.Body.Close()
		return
	}
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected %s dead after stop, but got HTTP %d", endpoint, resp.StatusCode)
	}
}

func waitTaskTerminal(t *testing.T, svc *core.Service, taskID string, timeout time.Duration) core.RunTask {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, task := range svc.RunTasks() {
			if task.TaskId == taskID {
				switch task.State {
				case "done", "failed", "cancelled":
					return task
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("run task %s timed out", taskID)
	return core.RunTask{}
}

// INV-SVC-03: Concurrent standalone services bind distinct ports, survive restart under
// KeepServicesOnQuit, get adopted with matching PID/port, and stop independently without orphans.
func TestStandaloneMultiServiceAndAdoption(t *testing.T) {
	allowParallel(t)
	env, svc1, engineName, models := setupLocalNodeFakeWorkspace(t, []string{"Multi-A.gguf", "Multi-B.gguf"})
	ctx := context.Background()

	mustJSON := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	if _, apiErr := svc1.UpdateSettings(map[string]json.RawMessage{
		"keep_services_on_quit": mustJSON(true),
	}); apiErr != nil {
		t.Fatalf("UpdateSettings keep_services_on_quit: %+v", apiErr)
	}

	var trackedPIDs []int64
	t.Cleanup(func() {
		for _, pid := range trackedPIDs {
			if pid <= 0 {
				continue
			}
			if proc, err := os.FindProcess(int(pid)); err == nil {
				_ = proc.Kill()
			}
		}
	})

	stA, apiErr := svc1.StartStandalone(ctx, core.StandaloneStartRequest{
		Model: models[0], Engine: engineName, ContextSize: 4096,
	})
	if apiErr != nil {
		t.Fatalf("StartStandalone A: %+v", apiErr)
	}
	if stA.Pid > 0 {
		trackedPIDs = append(trackedPIDs, stA.Pid)
	}
	stB, apiErr := svc1.StartStandalone(ctx, core.StandaloneStartRequest{
		Model: models[1], Engine: engineName, ContextSize: 4096,
	})
	if apiErr != nil {
		t.Fatalf("StartStandalone B: %+v", apiErr)
	}
	if stB.Pid > 0 {
		trackedPIDs = append(trackedPIDs, stB.Pid)
	}
	runA := waitManagedServiceState(t, svc1, stA.ServiceID, "running", 30*time.Second)
	runB := waitManagedServiceState(t, svc1, stB.ServiceID, "running", 30*time.Second)
	trackedPIDs = []int64{runA.Pid, runB.Pid}
	if runA.Pid <= 0 || runB.Pid <= 0 || runA.Pid == runB.Pid {
		t.Fatalf("expected two distinct live PIDs, got A=%d B=%d", runA.Pid, runB.Pid)
	}
	if runA.Port <= 0 || runB.Port <= 0 || runA.Port == runB.Port {
		t.Fatalf("expected two distinct live ports, got A=%d B=%d", runA.Port, runB.Port)
	}
	assertEndpointHTTP(t, runA.Endpoint, true)
	assertEndpointHTTP(t, runB.Endpoint, true)

	// Shut down svc1 with KeepServicesOnQuit=true -> both processes must stay alive.
	shutCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	_ = svc1.Shutdown(shutCtx)
	cancel()
	assertEndpointHTTP(t, runA.Endpoint, true)
	assertEndpointHTTP(t, runB.Endpoint, true)

	// Open fresh svc2 on the same workspace -> both live services must be adopted.
	svc2, err := core.New(ctx, env.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// Ensure neither engine process leaks even if assertions fail.
		c, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		_ = svc2.ShutdownWithOptions(c, true)
	}()

	var adopted []core.EngineState
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		adopted = svc2.ManagedServices()
		if len(adopted) == 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(adopted) != 2 {
		t.Fatalf("expected 2 adopted services after restart, got %+v", adopted)
	}
	gotByID := map[string]core.EngineState{}
	for _, st := range adopted {
		gotByID[st.ServiceID] = st
	}
	if gotByID[runA.ServiceID].Pid != runA.Pid || gotByID[runA.ServiceID].Port != runA.Port {
		t.Fatalf("adopted service A mismatch: got=%+v want pid=%d port=%d", gotByID[runA.ServiceID], runA.Pid, runA.Port)
	}
	if gotByID[runB.ServiceID].Pid != runB.Pid || gotByID[runB.ServiceID].Port != runB.Port {
		t.Fatalf("adopted service B mismatch: got=%+v want pid=%d port=%d", gotByID[runB.ServiceID], runB.Pid, runB.Port)
	}

	// Stopping A must leave B running; stopping B leaves zero services and no surviving endpoints.
	if _, apiErr := svc2.StopManagedService(runA.ServiceID); apiErr != nil {
		t.Fatalf("StopManagedService A: %+v", apiErr)
	}
	waitManagedServiceState(t, svc2, runA.ServiceID, "gone", 15*time.Second)
	trackedPIDs[0] = 0
	assertEndpointHTTP(t, runA.Endpoint, false)
	assertEndpointHTTP(t, runB.Endpoint, true)

	if _, apiErr := svc2.StopManagedService(runB.ServiceID); apiErr != nil {
		t.Fatalf("StopManagedService B: %+v", apiErr)
	}
	waitManagedServiceState(t, svc2, runB.ServiceID, "gone", 15*time.Second)
	trackedPIDs[1] = 0
	assertEndpointHTTP(t, runB.Endpoint, false)
	if rem := svc2.ManagedServices(); len(rem) != 0 {
		t.Fatalf("expected 0 remaining services, got %+v", rem)
	}
}

func runSingleSVGBenchmark(t *testing.T, svc *core.Service, engineName, modelName string, live core.EngineState) core.RunTask {
	t.Helper()
	cands, apiErr := svc.PrepareLocalCandidates(context.Background(), core.LocalCandidateRequest{
		ModelName:     modelName,
		EngineName:    engineName,
		Bundles:       []string{"zh-svg-pelican"},
		ServicePID:    live.Pid,
		Endpoint:      live.Endpoint,
		ReasoningMode: core.ReasoningModeOff,
	})
	if apiErr != nil {
		t.Fatalf("PrepareLocalCandidates: %+v", apiErr)
	}
	existing := live
	tasks, apiErr := svc.StartCandidateRuns(core.CandidateRunsRequest{
		Candidates:        cands,
		AllowSingleBundle: true,
		ExistingService:   &existing,
	})
	if apiErr != nil || len(tasks) != 1 {
		t.Fatalf("StartCandidateRuns: tasks=%+v err=%+v", tasks, apiErr)
	}
	return waitTaskTerminal(t, svc, tasks[0].TaskId, 2*time.Minute)
}

// INV-RPT-02: CreateReport merges real sealed runs into studio.json v3 and CompareReports
// aligns runs, computes speed ratio, and preserves nil for missing quality metrics.
func TestReportCreateAndCompareRealCLI(t *testing.T) {
	allowParallel(t)
	_, svc, engineName, models := setupLocalNodeFakeWorkspace(t, []string{"Report-Model.gguf"})
	ctx := context.Background()

	st, apiErr := svc.StartStandalone(ctx, core.StandaloneStartRequest{
		Model: models[0], Engine: engineName, ContextSize: 4096,
	})
	if apiErr != nil {
		t.Fatalf("StartStandalone: %+v", apiErr)
	}
	defer func() { _, _ = svc.StopManagedService(st.ServiceID) }()
	live := waitManagedServiceState(t, svc, st.ServiceID, "running", 30*time.Second)

	t1 := runSingleSVGBenchmark(t, svc, engineName, models[0], live)
	t2 := runSingleSVGBenchmark(t, svc, engineName, models[0], live)
	if t1.State != "done" || t2.State != "done" || t1.RunPath == nil || t2.RunPath == nil {
		t.Fatalf("expected 2 completed runs, got t1=%+v t2=%+v", t1, t2)
	}

	combined, apiErr := svc.CreateReport(core.CreateReportRequest{
		RunPaths: []string{*t1.RunPath, *t2.RunPath},
	})
	if apiErr != nil {
		t.Fatalf("CreateReport combined: %+v", apiErr)
	}
	if len(combined.RunIds) != 2 || combined.Unreadable {
		t.Fatalf("unexpected combined report summary: %+v", combined)
	}
	idx, apiErr := svc.ReportIndex(combined.Path)
	if apiErr != nil || idx == nil || len(idx.Runs) != 2 {
		t.Fatalf("ReportIndex combined: idx=%+v err=%+v", idx, apiErr)
	}

	rep1, apiErr := svc.CreateReport(core.CreateReportRequest{RunPaths: []string{*t1.RunPath}})
	if apiErr != nil {
		t.Fatalf("CreateReport rep1: %+v", apiErr)
	}
	rep2, apiErr := svc.CreateReport(core.CreateReportRequest{RunPaths: []string{*t2.RunPath}})
	if apiErr != nil {
		t.Fatalf("CreateReport rep2: %+v", apiErr)
	}
	cmp, apiErr := svc.CompareReports(rep1.Path, rep2.Path)
	if apiErr != nil {
		t.Fatalf("CompareReports: %+v", apiErr)
	}
	if len(cmp.Runs) != 1 || cmp.Runs[0].Left == nil || cmp.Runs[0].Right == nil {
		t.Fatalf("unexpected CompareReports runs: %+v", cmp.Runs)
	}
	if cmp.Runs[0].SpeedMetric == "" || cmp.Runs[0].SpeedupRatio == nil || *cmp.Runs[0].SpeedupRatio <= 0 {
		t.Fatalf("expected positive speedup ratio, got %+v", cmp.Runs[0])
	}
	// SVG-only bundle has no rule-graded quality denominator -> must stay nil, never fabricated 0.
	if cmp.Runs[0].Left.Rate != nil || cmp.Runs[0].Right.Rate != nil {
		t.Fatalf("expected nil quality pass rate for SVG-only runs, got left=%v right=%v",
			cmp.Runs[0].Left.Rate, cmp.Runs[0].Right.Rate)
	}
}

// INV-DIRTY-01: Studio refuses to auto-bypass a dirty host while the recorded old process is
// still alive, and auto-recovers via --recovery-confirm/--recovery-note once it is dead.
func TestDirtyHostRecoveryRealCLI(t *testing.T) {
	allowParallel(t)
	env, svc, engineName, models := setupLocalNodeFakeWorkspace(t, []string{"Dirty-A.gguf", "Dirty-B.gguf"})
	ctx := context.Background()

	stA, apiErr := svc.StartStandalone(ctx, core.StandaloneStartRequest{
		Model: models[0], Engine: engineName, ContextSize: 4096,
	})
	if apiErr != nil {
		t.Fatalf("StartStandalone A: %+v", apiErr)
	}
	defer func() { _, _ = svc.StopManagedService(stA.ServiceID) }()
	stB, apiErr := svc.StartStandalone(ctx, core.StandaloneStartRequest{
		Model: models[1], Engine: engineName, ContextSize: 4096,
	})
	if apiErr != nil {
		t.Fatalf("StartStandalone B: %+v", apiErr)
	}
	defer func() { _, _ = svc.StopManagedService(stB.ServiceID) }()
	liveA := waitManagedServiceState(t, svc, stA.ServiceID, "running", 30*time.Second)
	liveB := waitManagedServiceState(t, svc, stB.ServiceID, "running", 30*time.Second)

	writeDirty := func(token string, target core.EngineState) {
		raw, err := json.Marshal(map[string]any{
			"schema_version":      1,
			"dirty":               true,
			"dirty_token":         token,
			"run_id":              "run-prior-dirty",
			"kind":                "run",
			"endpoint":            target.Endpoint,
			"server_pid":          target.Pid,
			"process_start_ticks": target.StartTicks,
			"request_id":          "req-1",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(env.Options.HostStatePath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Old dirty process (liveB) is still alive -> Studio must NOT pass --recovery-confirm; CLI must block.
	writeDirty("tok-still-alive", liveB)
	blocked := runSingleSVGBenchmark(t, svc, engineName, models[0], liveA)
	if blocked.State != "failed" {
		t.Fatalf("expected dirty host with alive old process to fail, got state=%q task=%+v", blocked.State, blocked)
	}
	hasDirtyReason := (blocked.Error != nil && slices.Contains(blocked.Error.Limitations, "dirty_service_requires_bound_recovery")) ||
		(blocked.Exit != nil && slices.Contains(blocked.Exit.Limitations, "dirty_service_requires_bound_recovery"))
	if !hasDirtyReason {
		t.Fatalf("expected dirty_service_requires_bound_recovery limitation, got err=%+v exit=%+v", blocked.Error, blocked.Exit)
	}
	for _, rec := range env.Recorder.Records() {
		if slices.Contains(rec.Argv, "--recovery-confirm") {
			t.Fatalf("Studio must not inject --recovery-confirm while old dirty process is alive: %v", rec.Argv)
		}
	}

	// 2. Stop liveB so the old dirty process is genuinely dead -> Studio auto-recovers via real CLI.
	if _, apiErr := svc.StopManagedService(liveB.ServiceID); apiErr != nil {
		t.Fatalf("StopManagedService B: %+v", apiErr)
	}
	waitManagedServiceState(t, svc, liveB.ServiceID, "gone", 15*time.Second)

	writeDirty("tok-dead-proc", liveB)
	recovered := runSingleSVGBenchmark(t, svc, engineName, models[0], liveA)
	if recovered.State != "done" {
		t.Fatalf("expected auto-recovery run to complete once old process is dead, got %+v", recovered)
	}
	sawRecoveryConfirm := false
	for _, rec := range env.Recorder.Records() {
		if slices.Contains(rec.Argv, "--recovery-confirm") && slices.Contains(rec.Argv, "tok-dead-proc") {
			sawRecoveryConfirm = true
			break
		}
	}
	if !sawRecoveryConfirm {
		t.Fatal("expected CLI invocation to include --recovery-confirm tok-dead-proc")
	}
	var hostAfter struct {
		Dirty bool `json:"dirty"`
	}
	rawAfter, err := os.ReadFile(env.Options.HostStatePath)
	if err != nil || json.Unmarshal(rawAfter, &hostAfter) != nil || hostAfter.Dirty {
		t.Fatalf("expected host-state.json cleared (dirty=false) after recovery, raw=%s err=%v", string(rawAfter), err)
	}
}
