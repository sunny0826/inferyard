package core

import (
	"context"
	"math"
	"slices"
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
	mustAPI(t, apiErr)
	mustAPI(t, s.saveSweep(&rec))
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
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.startErr[2000], f.readyErr[3000], f.runFail[4000] = Err("insufficient_memory"), Err("engine_start_failed"), true
	rec := sweepRunnerRecord("mixed", 1000, 2000, 3000, 4000, 5000)
	rec.Items[4].Status, rec.Items[4].Reason = SweepItemExcluded, SweepExcludeMemoryExceeded
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, apiErr := env.s.LoadSweep("mixed")
	mustAPI(t, apiErr)
	want := []string{SweepItemDone, SweepItemFailed, SweepItemFailed, SweepItemFailed, SweepItemExcluded}
	for i, it := range got.Items {
		if it.Status != want[i] {
			t.Errorf("item %d status %s want %s (%+v)", i, it.Status, want[i], it.Error)
		}
	}
	if done := got.Items[0]; done.RunID != "run-svc-1000" || done.ReportPath == "" || *done.Metrics.Passed != 97 || done.Exclusivity != "exclusive" || len(done.Command) == 0 || done.FinishedAt == "" {
		t.Fatalf("done item %+v", done)
	}
	if got.Items[1].Error.Code != "insufficient_memory" || got.Items[2].Error.Code != "engine_start_failed" || len(got.Items[2].LogTail) == 0 || got.Items[3].Error.Code != "cli_error" ||
		got.State != SweepStateCompleted || env.s.ActiveSweepID() != "" || got.Items[3].RunID != "run-svc-4000" || got.Items[3].RunPath == "" {
		t.Fatalf("unexpected mixed sweep outcome: state=%s active=%q items=%+v", got.State, env.s.ActiveSweepID(), got.Items)
	}
	if slices.Contains(f.stopped, "someone-else") || f.maxActive != 1 || f.active != 0 || len(f.started) != len(f.stopped) {
		t.Fatalf("service lifecycle: max %d active %d started %v stopped %v", f.maxActive, f.active, f.started, f.stopped)
	}
}

func TestSweepRunnerCancelStopsServiceAndSkipsRest(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.block = true
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("cancel", 1000, 2000))
	<-f.runStarted
	mustAPI(t, env.s.CancelSweep("cancel"))
	waitSweepDone(t, done)
	got, _ := env.s.LoadSweep("cancel")
	if got.State != SweepStateCancelled || got.Items[0].Status != SweepItemSkipped || got.Items[1].Status != SweepItemSkipped ||
		f.active != 0 || f.tasks["task-svc-1000"].State != "cancelled" || len(f.started) != 1 {
		t.Fatalf("cancel result %+v active=%d tasks=%+v", got, f.active, f.tasks)
	}
	if env.s.CancelSweep("cancel") == nil {
		t.Fatal("cancel after finish accepted")
	}
}

func TestSweepRunnerInterruptedThenContinueRestartsCurrentItem(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.block = true
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("resume", 1000, 2000))
	<-f.runStarted
	env.s.mu.Lock()
	env.s.sweepCancel()
	env.s.mu.Unlock()
	waitSweepDone(t, done)
	if got, _ := env.s.LoadSweep("resume"); got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemRunning || got.Items[0].RunPath != "/runs/svc-1000" {
		t.Fatalf("interrupted view %+v", got)
	}
	f.block = false
	_, apiErr := env.s.ContinueSweep(context.Background(), "resume", false)
	mustAPI(t, apiErr)
	waitSweepDone(t, env.s.sweepDone)
	if got, _ := env.s.LoadSweep("resume"); got.State != SweepStateCompleted || got.Items[0].Status != SweepItemDone || got.Items[1].Status != SweepItemDone || len(f.fresh) != 3 || f.fresh[1] != "svc-1000" {
		t.Fatalf("continued %+v fresh %v", got, f.fresh)
	}
	if _, err := env.s.ContinueSweep(context.Background(), "resume", false); err == nil {
		t.Fatal("completed sweep continued")
	}
}

func TestSweepRunnerRestartResetsPartialAttempt(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	rec := sweepRunnerRecord("rerun", 1000)
	it := &rec.Items[0]
	rec.State, it.Status, it.RunPath, it.RunID, it.Exclusivity = SweepStateInterrupted, SweepItemRunning, "/runs/old", "old-run", ExclusivityExternal
	env.s.sweepTarget = f
	mustAPI(t, env.s.saveSweep(&rec))
	_, apiErr := env.s.ContinueSweep(context.Background(), "rerun", false)
	mustAPI(t, apiErr)
	waitSweepDone(t, env.s.sweepDone)
	got, _ := env.s.LoadSweep("rerun")
	if item := got.Items[0]; item.Status != SweepItemDone || item.RunPath != "/runs/svc-1000" || item.RunID != "run-svc-1000" || item.Exclusivity != ExclusivityExclusive || len(f.fresh) != 1 {
		t.Fatalf("restart kept stale attempt %+v fresh %v", item, f.fresh)
	}
}

func TestSweepRunnerScanErrorInterruptsInsteadOfRerunning(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.completeErr = Err("task_history_unreadable")
	rec := sweepRunnerRecord("scanerr", 1000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/sealed"
	env.s.sweepTarget = f
	mustAPI(t, env.s.saveSweep(&rec))
	_, apiErr := env.s.ContinueSweep(context.Background(), "scanerr", false)
	mustAPI(t, apiErr)
	waitSweepDone(t, env.s.sweepDone)
	if got, _ := env.s.LoadSweep("scanerr"); got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemRunning || got.Items[0].RunPath != "/runs/sealed" || len(f.started) != 0 {
		t.Fatalf("scan error %+v started %v", got, f.started)
	}
}

func TestSweepRunnerAbortsWhenServiceDoesNotStop(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.stopErr[1000] = Err("engine_stop_failed")
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("stuck", 1000, 2000)))
	if got, _ := env.s.LoadSweep("stuck"); got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemFailed || got.Items[0].Error.Code != "engine_stop_failed" || got.Items[1].Status != SweepItemPending {
		t.Fatalf("stop failure %+v", got)
	}
}

func TestSweepHoldsQueueAgainstOtherWork(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	hold, apiErr := env.s.claimSweepOn("hold", LocalNodeID, false)
	mustAPI(t, apiErr)
	defer env.s.abortClaim(hold)
	env.s.mu.Lock()
	blocked, own := env.s.admitRunLocked(), env.s.admitRunForLocked("hold")
	env.s.mu.Unlock()
	if blocked == nil || blocked.Details["reason"] != "sweep_active" || own != nil {
		t.Fatalf("admission blocked=%v own=%v", blocked, own)
	}
	if _, err := env.s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}); err == nil {
		t.Fatal("standalone start allowed during sweep")
	}
	if _, err := env.s.claimSweepOn("other", LocalNodeID, true); err == nil || err.Details["reason"] != "sweep_active" {
		t.Fatalf("second sweep: %v", err)
	}
}

func TestSweepPreflightListsRunningServices(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	addTestRunningService(t, env.s, "busy", nil)
	if _, err := env.s.claimSweepOn("pre", LocalNodeID, false); err == nil || err.Details["reason"] != "sweep_services_running" || !slices.Equal(err.Details["services"].([]string), []string{"busy"}) {
		t.Fatalf("preflight %v", err)
	}
	pre, apiErr := env.s.claimSweepOn("pre", LocalNodeID, true, "busy")
	mustAPI(t, apiErr)
	env.s.abortClaim(pre)
}

func TestLocalSweepTargetStartsWithoutSavingPreset(t *testing.T) {
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4}, nil)
	local, apiErr := s.claimSweepOn("local", LocalNodeID, false)
	mustAPI(t, apiErr)
	defer s.abortClaim(local)
	target := localSweepTarget{s: s}
	svc, command, apiErr := target.StartService(context.Background(), "local", StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096})
	mustAPI(t, apiErr)
	if len(command) < 2 || command[0] == "" {
		t.Fatalf("command %v", command)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, apiErr = target.WaitReady(ctx, svc.ServiceID)
	mustAPI(t, apiErr)
	if presets := s.RecentServices(); len(presets) != 0 {
		t.Fatalf("sweep launch saved presets: %+v", presets)
	}
	mustAPI(t, target.StopService(ctx, "local", svc.ServiceID))
	if st, ok := s.ManagedService(svc.ServiceID); ok && isActiveServiceState(st.State) {
		t.Fatalf("service still active: %+v", st)
	}
}

func TestSweepRunnerRedactsLogTail(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.logLine, f.readyErr[1000] = "Authorization: Bearer test-secret", Err("engine_start_failed")
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("redact", 1000)))
	if got, _ := env.s.LoadSweep("redact"); len(got.Items[0].LogTail) != 1 || strings.Contains(got.Items[0].LogTail[0], "test-secret") {
		t.Fatalf("log tail %v", got.Items[0].LogTail)
	}
}

func TestSweepRunnerCancelDuringReportSkipsItem(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.reportGate, f.reportEntered = make(chan struct{}), make(chan struct{}, 1)
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("late", 1000))
	<-f.reportEntered
	mustAPI(t, env.s.CancelSweep("late"))
	waitSweepDone(t, done)
	if got, _ := env.s.LoadSweep("late"); got.State != SweepStateCancelled || got.Items[0].Status != SweepItemSkipped || got.Items[0].Metrics != nil {
		t.Fatalf("cancel during report %+v", got)
	}
}

func TestSweepRunnerReportsCompletedRunWithoutRerun(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.complete["/runs/finished"] = true
	rec := sweepRunnerRecord("finished", 1000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/finished"
	env.s.sweepTarget = f
	mustAPI(t, env.s.saveSweep(&rec))
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := env.s.ContinueSweep(cancelled, "finished", false); err == nil || err.Code != "cancelled" {
		t.Fatalf("continue with cancelled ctx: %v", err)
	}
	_, apiErr := env.s.ContinueSweep(context.Background(), "finished", false)
	mustAPI(t, apiErr)
	waitSweepDone(t, env.s.sweepDone)
	if got, _ := env.s.LoadSweep("finished"); got.Items[0].Status != SweepItemDone || got.Items[0].RunID != "report-run" || len(f.started) != 0 || len(f.reports) != 1 {
		t.Fatalf("completed run %+v started %v reports %v", got.Items[0], f.started, f.reports)
	}
}

func TestSweepRunnerCancelWithStuckServiceIsInterrupted(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.block, f.stopErr[1000] = true, Err("engine_stop_failed")
	done := startFakeSweep(t, env.s, f, sweepRunnerRecord("stuckcancel", 1000, 2000))
	<-f.runStarted
	mustAPI(t, env.s.CancelSweep("stuckcancel"))
	waitSweepDone(t, done)
	if got, _ := env.s.LoadSweep("stuckcancel"); got.State != SweepStateInterrupted || got.Items[0].Error == nil || got.Items[0].Error.Code != "engine_stop_failed" {
		t.Fatalf("stuck cancel %+v", got)
	}
}

func TestSweepRecordRejectsLANItemsAndBadReasoning(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	rec := sweepRunnerRecord("lan", 1000)
	rec.Items[0].Request.LANAccess = true
	if env.s.saveSweep(&rec) == nil {
		t.Fatal("LAN item request saved")
	}
	base := StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 4096}
	if _, err := env.s.StartSweep(context.Background(), SweepStartRequest{Base: base, ReasoningMode: "bogus"}); err == nil || err.Code != "invalid_input" {
		t.Fatalf("bogus reasoning: %v", err)
	}
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := env.s.StartSweep(context.Background(), SweepStartRequest{Base: base, SpeedFloorTPS: bad}); err == nil || err.Code != "invalid_input" {
			t.Fatalf("bad speed floor %v: %v", bad, err)
		}
	}
	if env.s.ActiveSweepID() != "" {
		t.Fatal("sweep lock leaked")
	}
}

func TestContinueSweepRejectsActiveSweepBeforeCancellingLeftoverRuns(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.tasks["leftover-task-1"] = &RunTask{TaskId: "leftover-task-1", State: "running"}
	rec := sweepRunnerRecord("resumed-while-busy", 1000)
	rec.NodeID, rec.State, rec.Items[0].Status, rec.Items[0].TaskID = "node-remote-1", SweepStateInterrupted, SweepItemRunning, "leftover-task-1"
	env.s.sweepTarget = f
	mustAPI(t, env.s.saveSweep(&rec))
	hold, apiErr := env.s.claimSweepOn("other-sweep", LocalNodeID, false)
	mustAPI(t, apiErr)
	defer env.s.abortClaim(hold)

	if _, err := env.s.ContinueSweep(context.Background(), "resumed-while-busy", false); err == nil || err.Code != "conflict" {
		t.Fatalf("expected sweep_active conflict, got %v", err)
	}
	if f.tasks["leftover-task-1"].State != "running" {
		t.Fatalf("ContinueSweep cancelled leftover run while another sweep held lock: state=%s", f.tasks["leftover-task-1"].State)
	}
}

func TestActiveSweepBlocksWorkspaceCleanupAndAssetDeletion(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	hold, apiErr := env.s.claimSweepOn("active-sweep-1", LocalNodeID, false)
	mustAPI(t, apiErr)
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

func TestSweepPausesOnDirtyHostLockInsteadOfFailingTheRest(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.runErr[2000] = Err("dirty_service_requires_bound_recovery")
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("dirty", 1000, 2000, 3000)))
	got, _ := env.s.LoadSweep("dirty")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemDone {
		t.Fatalf("state %s items %+v", got.State, got.Items)
	}
	for _, it := range got.Items[1:] {
		if it.Status != SweepItemPending || it.Error != nil {
			t.Fatalf("blocked and later items should wait for Continue: %+v", it)
		}
	}
}

func TestSweepCancelDuringDirtyItemStopIsCancelled(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.runErr[1000] = Err("dirty_service_requires_bound_recovery")
	f.onStop = func() { _ = env.s.CancelSweep("dirtycancel") }
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("dirtycancel", 1000, 2000)))
	if got, _ := env.s.LoadSweep("dirtycancel"); got.State != SweepStateCancelled {
		t.Fatalf("cancel during a dirty item's stop must stay cancelled: %+v", got)
	}
}
