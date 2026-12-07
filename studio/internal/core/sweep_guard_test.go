package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepLockBlocksOutsideStartsAndStops(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	claim, apiErr := env.s.claimSweepOn("hold", LocalNodeID, false)
	mustAPI(t, apiErr)
	defer env.s.abortClaim(claim)
	ctx := context.Background()
	blocked := map[string]*ApiError{
		"StopActiveServicesAndWait": env.s.StopActiveServicesAndWait(ctx),
		"StopManagedServiceAndWait": env.s.StopManagedServiceAndWait(ctx, "svc"),
		"StopPrimaryEngineAndWait":  env.s.StopPrimaryEngineAndWait(ctx),
		"stopEngineForHandoff":      env.s.stopEngineForHandoff(ctx),
	}
	_, blocked["StopEngine"] = env.s.StopEngine()
	_, blocked["StopManagedService"] = env.s.StopManagedService("svc")
	_, blocked["startFromStartup"] = env.s.startFromStartup(Startup{}, EngineOriginBenchmark, "candidate")
	for name, err := range blocked {
		if err == nil || err.Details["reason"] != "sweep_active" {
			t.Errorf("%s during sweep: %v", name, err)
		}
	}
	mustAPI(t, env.s.stopActiveServicesAndWait(ctx, "hold"))
}

func TestSweepCancelReachesPreparingClaim(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	claim, apiErr := env.s.claimSweepOn("prep", LocalNodeID, false)
	mustAPI(t, apiErr)
	prepCtx, stop := claim.prepareContext(context.Background())
	defer stop()
	mustAPI(t, env.s.CancelSweep("prep"))
	if prepCtx.Err() == nil {
		t.Fatal("prepare context not cancelled")
	}
	waited := make(chan struct{})
	go func() { env.s.waitSweepDone(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("shutdown wait returned before claim released")
	case <-time.After(50 * time.Millisecond):
	}
	env.s.abortClaim(claim)
	<-waited

	caller, cancel := context.WithCancel(context.Background())
	again, _ := env.s.claimSweepOn("prep2", LocalNodeID, false)
	ctx2, stop2 := again.prepareContext(caller)
	defer stop2()
	cancel()
	waitChan(t, ctx2.Done(), "caller cancel did not reach prepare context")
	stop2()
	if again.ctx.Err() != nil {
		t.Fatal("caller cancel leaked into background sweep context")
	}
	env.s.abortClaim(again)
}

func TestStartSweepValidatesBeforeStoppingServices(t *testing.T) {
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4}, nil)
	svc, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096})
	mustAPI(t, apiErr)
	waitManagedServiceState(t, s, svc.ServiceID, "running")
	if _, err := s.StartSweep(context.Background(), SweepStartRequest{Base: StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096}, StopRunningServices: true, ConfirmedStopServices: []string{svc.ServiceID}}); err == nil || err.Code != "invalid_input" {
		t.Fatalf("empty axes: %v", err)
	}
	if st, ok := s.ManagedService(svc.ServiceID); !ok || st.State != "running" || s.ActiveSweepID() != "" {
		t.Fatalf("service stopped or lock leaked: st=%+v active=%q", st, s.ActiveSweepID())
	}
}

func TestSweepRunnerUserCancelDuringLastStopIsCancelled(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.onStop = func() { _ = env.s.CancelSweep("laststop") }
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("laststop", 1000)))
	if got, _ := env.s.LoadSweep("laststop"); got.State != SweepStateCancelled || got.Items[0].Status != SweepItemDone {
		t.Fatalf("cancel during last stop %+v", got)
	}
}

func TestSweepHelpersFreezeAndRedact(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	if mode, _ := env.s.resolveSweepReasoning(""); mode != ReasoningModeOff {
		t.Fatalf("empty reasoning froze as %q", mode)
	}
	for _, tc := range []struct{ a, b, want string }{
		{ExclusivityExclusive, ExclusivityExternal, ExclusivityExternal},
		{ExclusivityExternal, "", ExclusivityExternal},
		{ExclusivityExternal, ExclusivityExclusive, ExclusivityExternal},
	} {
		if got := upgradeExclusivity(tc.a, tc.b); got != tc.want {
			t.Fatalf("upgradeExclusivity(%q, %q) = %q, want %q", tc.a, tc.b, got, tc.want)
		}
	}
	tail := redactLogTail([]string{"-----BEGIN PRIVATE KEY-----", "c2VjcmV0LWJvZHk=", "-----END PRIVATE KEY-----", "ok"})
	if joined := strings.Join(tail, "\n"); strings.Contains(joined, "c2VjcmV0LWJvZHk=") || !strings.Contains(joined, "ok") {
		t.Fatalf("pem not redacted: %v", tail)
	}
	if serviceLabel(EngineState{Model: "/m/tiny.gguf", Executable: "llama-server"}) == "" {
		t.Fatal("primary engine label empty")
	}
	runDir := filepath.Join(env.ws, "results", "early-stop")
	mustWriteFile(t, filepath.Join(runDir, "manifest.json"), []byte("{}"), 0o644)
	if complete, err := (localSweepTarget{s: env.s}).RunComplete(runDir); complete || err == nil || err.Code != "run_unreadable" {
		t.Fatalf("unscanned existing run: complete=%v err=%v", complete, err)
	}
	_ = os.RemoveAll(runDir)
	if complete, err := (localSweepTarget{s: env.s}).RunComplete(runDir); complete || err != nil {
		t.Fatalf("missing run dir: complete=%v err=%v", complete, err)
	}
}

func TestReportLockWaitHonorsCancel(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	mustAPI(t, env.s.lockReports(context.Background()))
	defer env.s.unlockReports()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := env.s.lockReports(ctx); err == nil || err.Code != "cancelled" {
		t.Fatalf("lock wait: %v", err)
	}
}

func TestStartSweepKeepsServicesWhenNothingFits(t *testing.T) {
	const gib = int64(1 << 30)
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4, "big.gguf": 20 * gib}, appleHWJSON(8, 7))
	svc, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096})
	mustAPI(t, apiErr)
	waitManagedServiceState(t, s, svc.ServiceID, "running")
	if _, err := s.StartSweep(context.Background(), SweepStartRequest{
		Base: StandaloneStartRequest{Model: "big.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}, StopRunningServices: true, ConfirmedStopServices: []string{svc.ServiceID},
	}); err == nil || err.Code != "sweep_nothing_to_run" {
		t.Fatalf("oversized sweep: %v", err)
	}
	if st, ok := s.ManagedService(svc.ServiceID); !ok || st.State != "running" {
		t.Fatalf("service stopped for sweep that could not run: %+v", st)
	}
}

func TestStartSweepPlansOnFreshSnapshotNotStaleOne(t *testing.T) {
	const gib = int64(1 << 30)
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"mid.gguf": 6 * gib}, appleHWJSON(32, 30))
	s.mu.Lock()
	s.device.Snapshot = appleHWJSON(32, 2)
	s.mu.Unlock()
	s.sweepTarget = newFakeSweepTarget()
	rec, apiErr := s.StartSweep(context.Background(), SweepStartRequest{
		Base: StandaloneStartRequest{Model: "mid.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}},
	})
	mustAPI(t, apiErr)
	s.waitSweepDone()
	if got, _ := s.LoadSweep(rec.ID); got.Items[0].Status != SweepItemDone {
		t.Fatalf("item %+v", got.Items[0])
	}
}

func TestSweepCancelDuringCompletenessCheckIsCancelled(t *testing.T) {
	env, f := newSweepStoreEnv(t, "", 1, 0), newFakeSweepTarget()
	f.completeErr = Err("run_unreadable")
	f.onComplete = func() { _ = env.s.CancelSweep("checking") }
	rec := sweepRunnerRecord("checking", 1000, 2000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/sealed"
	env.s.sweepTarget = f
	mustAPI(t, env.s.saveSweep(&rec))
	_, apiErr := env.s.ContinueSweep(context.Background(), "checking", false)
	mustAPI(t, apiErr)
	waitSweepDone(t, env.s.sweepDone)
	if got, _ := env.s.LoadSweep("checking"); got.State != SweepStateCancelled || got.Items[0].Status != SweepItemSkipped || got.Items[1].Status != SweepItemSkipped {
		t.Fatalf("cancel during check %+v", got)
	}
}
