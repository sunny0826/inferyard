package core

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func sweepRunnerRecord(id string, contexts ...int64) SweepRecord {
	rec := sweepFixture(id, now())
	rec.State, rec.Items = SweepStateRunning, nil
	for i, ctx := range contexts {
		req := StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: ctx}
		rec.Items = append(rec.Items, SweepItem{SweepPlanItem: SweepPlanItem{Index: i, Status: SweepItemPending, Request: req}, Round: sweepParamRound})
	}
	return rec
}

func startFakeSweep(t *testing.T, s *Service, f *fakeSweepTarget, rec SweepRecord) chan struct{} {
	t.Helper()
	s.sweepTarget = f
	claim, apiErr := s.claimSweepOn(rec.ID, LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	s.launchSweep(claim, rec)
	return claim.done
}

func waitSweepDone(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("sweep did not finish")
	}
}

func TestSweepRunnerContinuesPastFailures(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.startErr[2000] = Err("insufficient_memory")
	f.readyErr[3000] = Err("engine_start_failed")
	f.runFail[4000] = true
	rec := sweepRunnerRecord("mixed", 1000, 2000, 3000, 4000, 5000)
	rec.Items[4].Status, rec.Items[4].Reason = SweepItemExcluded, SweepExcludeMemoryExceeded
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, apiErr := env.s.LoadSweep("mixed")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	want := []string{SweepItemDone, SweepItemFailed, SweepItemFailed, SweepItemFailed, SweepItemExcluded}
	for i, it := range got.Items {
		if it.Status != want[i] {
			t.Errorf("item %d status %s want %s (%+v)", i, it.Status, want[i], it.Error)
		}
	}
	done := got.Items[0]
	if done.RunID != "run-svc-1000" || done.ReportPath == "" || *done.Metrics.Passed != 97 || done.Exclusivity != "exclusive" || len(done.Command) == 0 || done.FinishedAt == "" {
		t.Fatalf("done item %+v", done)
	}
	if got.Items[1].Error.Code != "insufficient_memory" || got.Items[2].Error.Code != "engine_start_failed" || len(got.Items[2].LogTail) == 0 || got.Items[3].Error.Code != "cli_error" {
		t.Fatalf("failures %+v", got.Items[1:4])
	}
	if got.State != SweepStateCompleted || env.s.ActiveSweepID() != "" {
		t.Fatalf("state %s active %q", got.State, env.s.ActiveSweepID())
	}
	if got.Items[3].RunID != "run-svc-4000" || got.Items[3].RunPath == "" {
		t.Fatalf("failed run lost its run id: %+v", got.Items[3])
	}
	for _, id := range f.stopped {
		if id == "someone-else" {
			t.Fatal("stopped a service the sweep did not start")
		}
	}
	if f.maxActive != 1 || f.active != 0 || len(f.started) != len(f.stopped) {
		t.Fatalf("service lifecycle: max %d active %d started %v stopped %v", f.maxActive, f.active, f.started, f.stopped)
	}
}

func TestSweepRunnerCancelStopsServiceAndSkipsRest(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.block = true
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("cancel", 1000, 2000))
	<-f.runStarted
	if apiErr := env.s.CancelSweep("cancel"); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, done)
	got, _ := env.s.LoadSweep("cancel")
	if got.State != SweepStateCancelled || got.Items[0].Status != SweepItemSkipped || got.Items[1].Status != SweepItemSkipped {
		t.Fatalf("cancel result %+v", got)
	}
	if f.active != 0 || f.tasks["task-svc-1000"].State != "cancelled" || len(f.started) != 1 {
		t.Fatalf("cleanup: active %d tasks %+v started %v", f.active, f.tasks, f.started)
	}
	if apiErr := env.s.CancelSweep("cancel"); apiErr == nil {
		t.Fatal("cancel after finish accepted")
	}
}

func TestSweepRunnerInterruptedThenContinueRestartsCurrentItem(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.block = true
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("resume", 1000, 2000))
	<-f.runStarted
	env.s.mu.Lock()
	env.s.sweepCancel()
	env.s.mu.Unlock()
	waitSweepDone(t, done)
	got, _ := env.s.LoadSweep("resume")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemRunning || got.Items[0].RunPath != "/runs/svc-1000" {
		t.Fatalf("interrupted view %+v", got)
	}
	f.block = false
	if _, apiErr := env.s.ContinueSweep(context.Background(), "resume", false); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, env.s.sweepDone)
	got, _ = env.s.LoadSweep("resume")
	if got.State != SweepStateCompleted || got.Items[0].Status != SweepItemDone || got.Items[1].Status != SweepItemDone {
		t.Fatalf("continued %+v", got)
	}
	if len(f.fresh) != 3 || f.fresh[1] != "svc-1000" {
		t.Fatalf("fresh runs %v", f.fresh)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "resume", false); apiErr == nil {
		t.Fatal("completed sweep continued")
	}
}

func TestSweepRunnerRestartResetsPartialAttempt(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	rec := sweepRunnerRecord("rerun", 1000)
	it := &rec.Items[0]
	rec.State, it.Status, it.RunPath, it.RunID, it.Exclusivity = SweepStateInterrupted, SweepItemRunning, "/runs/old", "old-run", ExclusivityExternal
	env.s.sweepTarget = f
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "rerun", false); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, env.s.sweepDone)
	got, _ := env.s.LoadSweep("rerun")
	item := got.Items[0]
	if item.Status != SweepItemDone || item.RunPath != "/runs/svc-1000" || item.RunID != "run-svc-1000" || item.Exclusivity != ExclusivityExclusive || len(f.fresh) != 1 {
		t.Fatalf("restart kept stale attempt %+v fresh %v", item, f.fresh)
	}
}

func TestSweepRunnerScanErrorInterruptsInsteadOfRerunning(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.completeErr = Err("task_history_unreadable")
	rec := sweepRunnerRecord("scanerr", 1000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/sealed"
	env.s.sweepTarget = f
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "scanerr", false); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, env.s.sweepDone)
	got, _ := env.s.LoadSweep("scanerr")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemRunning || got.Items[0].RunPath != "/runs/sealed" || len(f.started) != 0 {
		t.Fatalf("scan error %+v started %v", got, f.started)
	}
}

func TestSweepRunnerAbortsWhenServiceDoesNotStop(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.stopErr[1000] = Err("engine_stop_failed")
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("stuck", 1000, 2000)))
	got, _ := env.s.LoadSweep("stuck")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemFailed || got.Items[0].Error.Code != "engine_stop_failed" || got.Items[1].Status != SweepItemPending {
		t.Fatalf("stop failure %+v", got)
	}
}

func TestSweepHoldsQueueAgainstOtherWork(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	hold, apiErr := env.s.claimSweepOn("hold", LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	defer env.s.abortClaim(hold)
	env.s.mu.Lock()
	blocked := env.s.admitRunLocked()
	own := env.s.admitRunForLocked("hold")
	env.s.mu.Unlock()
	if blocked == nil || blocked.Details["reason"] != "sweep_active" || own != nil {
		t.Fatalf("admission blocked=%v own=%v", blocked, own)
	}
	if _, apiErr := env.s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}); apiErr == nil {
		t.Fatal("standalone start allowed during sweep")
	}
	if _, apiErr := env.s.claimSweepOn("other", LocalNodeID, true); apiErr == nil || apiErr.Details["reason"] != "sweep_active" {
		t.Fatalf("second sweep: %v", apiErr)
	}
}

func TestSweepPreflightListsRunningServices(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	env.s.mu.Lock()
	if env.s.services == nil {
		env.s.services = map[string]*engineEntry{}
	}
	env.s.services["busy"] = &engineEntry{state: EngineState{ServiceID: "busy", State: "running"}}
	env.s.mu.Unlock()
	defer func() {
		env.s.mu.Lock()
		delete(env.s.services, "busy")
		env.s.mu.Unlock()
	}()
	_, apiErr := env.s.claimSweepOn("pre", LocalNodeID, false)
	if apiErr == nil || apiErr.Details["reason"] != "sweep_services_running" {
		t.Fatalf("preflight %v", apiErr)
	}
	if ids, _ := apiErr.Details["services"].([]string); len(ids) != 1 || ids[0] != "busy" {
		t.Fatalf("services %v", apiErr.Details["services"])
	}
	pre, apiErr := env.s.claimSweepOn("pre", LocalNodeID, true, "busy")
	if apiErr != nil {
		t.Fatalf("stop-confirmed claim %v", apiErr)
	}
	env.s.abortClaim(pre)
}

func TestLocalSweepTargetStartsWithoutSavingPreset(t *testing.T) {
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4}, nil)
	local, apiErr := s.claimSweepOn("local", LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	defer s.abortClaim(local)
	target := localSweepTarget{s: s}
	req := StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096}
	svc, command, apiErr := target.StartService(context.Background(), "local", req)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if len(command) < 2 || command[0] == "" {
		t.Fatalf("command %v", command)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, apiErr := target.WaitReady(ctx, svc.ServiceID); apiErr != nil {
		t.Fatalf("ready: %v", apiErr)
	}
	if presets := s.RecentServices(); len(presets) != 0 {
		t.Fatalf("sweep launch saved presets: %+v", presets)
	}
	if apiErr := target.StopService(ctx, "local", svc.ServiceID); apiErr != nil {
		t.Fatal(apiErr)
	}
	if st, ok := s.ManagedService(svc.ServiceID); ok && isActiveServiceState(st.State) {
		t.Fatalf("service still active: %+v", st)
	}
}

func TestSweepRunnerRedactsLogTail(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.logLine = "Authorization: Bearer test-secret"
	f.readyErr[1000] = Err("engine_start_failed")
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("redact", 1000)))
	got, _ := env.s.LoadSweep("redact")
	if len(got.Items[0].LogTail) != 1 || strings.Contains(got.Items[0].LogTail[0], "test-secret") {
		t.Fatalf("log tail %v", got.Items[0].LogTail)
	}
}

func TestSweepRunnerCancelDuringReportSkipsItem(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.reportGate, f.reportEntered = make(chan struct{}), make(chan struct{}, 1)
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("late", 1000))
	<-f.reportEntered
	if apiErr := env.s.CancelSweep("late"); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, done)
	got, _ := env.s.LoadSweep("late")
	if got.State != SweepStateCancelled || got.Items[0].Status != SweepItemSkipped || got.Items[0].Metrics != nil {
		t.Fatalf("cancel during report %+v", got)
	}
}

func TestSweepRunnerReportsCompletedRunWithoutRerun(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.complete["/runs/finished"] = true
	rec := sweepRunnerRecord("finished", 1000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/finished"
	env.s.sweepTarget = f
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, apiErr := env.s.ContinueSweep(cancelled, "finished", false); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("continue with cancelled ctx: %v", apiErr)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "finished", false); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, env.s.sweepDone)
	got, _ := env.s.LoadSweep("finished")
	if got.Items[0].Status != SweepItemDone || got.Items[0].RunID != "report-run" || len(f.started) != 0 || len(f.reports) != 1 {
		t.Fatalf("completed run %+v started %v reports %v", got.Items[0], f.started, f.reports)
	}
}

func TestSweepRunnerCancelWithStuckServiceIsInterrupted(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.block = true
	f.stopErr[1000] = Err("engine_stop_failed")
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("stuckcancel", 1000, 2000))
	<-f.runStarted
	if apiErr := env.s.CancelSweep("stuckcancel"); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, done)
	got, _ := env.s.LoadSweep("stuckcancel")
	if got.State != SweepStateInterrupted || got.Items[0].Error == nil || got.Items[0].Error.Code != "engine_stop_failed" {
		t.Fatalf("stuck cancel %+v", got)
	}
}

func TestSweepRecordRejectsLANItemsAndBadReasoning(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	rec := sweepRunnerRecord("lan", 1000)
	rec.Items[0].Request.LANAccess = true
	if apiErr := env.s.saveSweep(&rec); apiErr == nil {
		t.Fatal("LAN item request saved")
	}
	if _, apiErr := env.s.StartSweep(context.Background(), SweepStartRequest{Base: StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}, ReasoningMode: "bogus"}); apiErr == nil || apiErr.Code != "invalid_input" {
		t.Fatalf("bogus reasoning: %v", apiErr)
	}
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, apiErr := env.s.StartSweep(context.Background(), SweepStartRequest{Base: StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}, SpeedFloorTPS: bad}); apiErr == nil || apiErr.Code != "invalid_input" {
			t.Fatalf("bad speed floor %v: %v", bad, apiErr)
		}
	}
	if env.s.ActiveSweepID() != "" {
		t.Fatal("sweep lock leaked")
	}
}

func TestContinueSweepRejectsActiveSweepBeforeCancellingLeftoverRuns(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.tasks["leftover-task-1"] = &RunTask{TaskId: "leftover-task-1", State: "running"}
	rec := sweepRunnerRecord("resumed-while-busy", 1000)
	rec.NodeID = "node-remote-1"
	rec.State = SweepStateInterrupted
	rec.Items[0].Status = SweepItemRunning
	rec.Items[0].TaskID = "leftover-task-1"
	env.s.sweepTarget = f
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	hold, apiErr := env.s.claimSweepOn("other-sweep", LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	defer env.s.abortClaim(hold)

	if _, apiErr := env.s.ContinueSweep(context.Background(), "resumed-while-busy", false); apiErr == nil || apiErr.Code != "conflict" {
		t.Fatalf("expected sweep_active conflict, got %v", apiErr)
	}
	if f.tasks["leftover-task-1"].State != "running" {
		t.Fatalf("ContinueSweep cancelled leftover run while another sweep held the lock: state=%s", f.tasks["leftover-task-1"].State)
	}
}

func TestActiveSweepBlocksWorkspaceCleanupAndAssetDeletion(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	hold, apiErr := env.s.claimSweepOn("active-sweep-1", LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	defer env.s.abortClaim(hold)

	if _, err := env.s.CleanWorkspaceArtifacts(); err == nil || err.Code != "run_active" {
		t.Fatalf("expected run_active during active sweep cleanup, got %v", err)
	}
	env.s.mu.Lock()
	busy := env.s.assetWorkspaceBusyLocked()
	env.s.mu.Unlock()
	if !busy {
		t.Fatal("assetWorkspaceBusyLocked must be true while activeSweep is set")
	}
}
