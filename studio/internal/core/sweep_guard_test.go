package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepLockBlocksOutsideStartsAndStops(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	claim, apiErr := env.s.claimSweepOn("hold", LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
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
	for name, apiErr := range blocked {
		if apiErr == nil || apiErr.Details["reason"] != "sweep_active" {
			t.Errorf("%s during sweep: %v", name, apiErr)
		}
	}
	if apiErr := env.s.stopActiveServicesAndWait(ctx, "hold"); apiErr != nil {
		t.Fatalf("sweep's own stop blocked: %v", apiErr)
	}
}

func TestSweepCancelReachesPreparingClaim(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	claim, apiErr := env.s.claimSweepOn("prep", LocalNodeID, false)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	prepCtx, stop := claim.prepareContext(context.Background())
	defer stop()
	if apiErr := env.s.CancelSweep("prep"); apiErr != nil {
		t.Fatalf("cancel while preparing: %v", apiErr)
	}
	if prepCtx.Err() == nil {
		t.Fatal("prepare context not cancelled")
	}
	waited := make(chan struct{})
	go func() { env.s.waitSweepDone(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("shutdown wait returned before the claim was released")
	case <-time.After(50 * time.Millisecond):
	}
	env.s.abortClaim(claim)
	<-waited
	caller, cancel := context.WithCancel(context.Background())
	again, _ := env.s.claimSweepOn("prep2", LocalNodeID, false)
	ctx2, stop2 := again.prepareContext(caller)
	defer stop2()
	cancel()
	select {
	case <-ctx2.Done():
	case <-time.After(time.Second):
		t.Fatal("caller cancel did not reach prepare context")
	}
	stop2()
	if again.ctx.Err() != nil {
		t.Fatal("caller cancel leaked into the background sweep context")
	}
	env.s.abortClaim(again)
}

func TestStartSweepValidatesBeforeStoppingServices(t *testing.T) {
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4}, nil)
	svc, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	waitManagedServiceState(t, s, svc.ServiceID, "running")
	_, apiErr = s.StartSweep(context.Background(), SweepStartRequest{Base: StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096}, StopRunningServices: true, ConfirmedStopServices: []string{svc.ServiceID}})
	if apiErr == nil || apiErr.Code != "invalid_input" {
		t.Fatalf("empty axes: %v", apiErr)
	}
	if st, ok := s.ManagedService(svc.ServiceID); !ok || st.State != "running" {
		t.Fatalf("service stopped by a sweep that failed validation: %+v", st)
	}
	if s.ActiveSweepID() != "" {
		t.Fatal("lock leaked")
	}
}

func TestSweepRunnerUserCancelDuringLastStopIsCancelled(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.onStop = func() { _ = env.s.CancelSweep("laststop") }
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("laststop", 1000)))
	got, _ := env.s.LoadSweep("laststop")
	if got.State != SweepStateCancelled || got.Items[0].Status != SweepItemDone {
		t.Fatalf("cancel during last stop %+v", got)
	}
}

func TestSweepHelpersFreezeAndRedact(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	if mode, _ := env.s.resolveSweepReasoning(""); mode != ReasoningModeOff {
		t.Fatalf("empty reasoning froze as %q", mode)
	}
	if got := upgradeExclusivity(ExclusivityExclusive, ExclusivityExternal); got != ExclusivityExternal {
		t.Fatalf("upgrade %s", got)
	}
	if got := upgradeExclusivity(ExclusivityExternal, ""); got != ExclusivityExternal {
		t.Fatalf("downgrade on empty %s", got)
	}
	if got := upgradeExclusivity(ExclusivityExternal, ExclusivityExclusive); got != ExclusivityExternal {
		t.Fatalf("downgrade on exclusive %s", got)
	}
	tail := redactLogTail([]string{"-----BEGIN PRIVATE KEY-----", "c2VjcmV0LWJvZHk=", "-----END PRIVATE KEY-----", "ok"})
	if joined := strings.Join(tail, "\n"); strings.Contains(joined, "c2VjcmV0LWJvZHk=") || !strings.Contains(joined, "ok") {
		t.Fatalf("pem not redacted: %v", tail)
	}
	if label := serviceLabel(EngineState{Model: "/m/tiny.gguf", Executable: "llama-server"}); label == "" {
		t.Fatal("primary engine label empty")
	}
	runDir := filepath.Join(env.ws, "results", "early-stop")
	mustWriteFile(t, filepath.Join(runDir, "manifest.json"), []byte("{}"), 0o644)
	if complete, apiErr := (localSweepTarget{s: env.s}).RunComplete(runDir); complete || apiErr == nil || apiErr.Code != "run_unreadable" {
		t.Fatalf("unscanned existing run: complete=%v err=%v", complete, apiErr)
	}
	_ = os.RemoveAll(runDir)
	if complete, apiErr := (localSweepTarget{s: env.s}).RunComplete(runDir); complete || apiErr != nil {
		t.Fatalf("missing run dir: complete=%v err=%v", complete, apiErr)
	}
}

func TestReportLockWaitHonorsCancel(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	env.s.reportMu.Lock()
	defer env.s.reportMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if apiErr := env.s.lockReports(ctx); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("lock wait: %v", apiErr)
	}
}

func TestStartSweepKeepsServicesWhenNothingFits(t *testing.T) {
	gib := int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": 8 * gib, "memory_available_bytes": 7 * gib}})
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4, "big.gguf": 20 * gib}, hw)
	svc, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engine, ContextSize: 4096})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	waitManagedServiceState(t, s, svc.ServiceID, "running")
	_, apiErr = s.StartSweep(context.Background(), SweepStartRequest{
		Base: StandaloneStartRequest{Model: "big.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}, StopRunningServices: true, ConfirmedStopServices: []string{svc.ServiceID},
	})
	if apiErr == nil || apiErr.Code != "sweep_nothing_to_run" {
		t.Fatalf("oversized sweep: %v", apiErr)
	}
	if st, ok := s.ManagedService(svc.ServiceID); !ok || st.State != "running" {
		t.Fatalf("service stopped for a sweep that could not run: %+v", st)
	}
}

func TestStartSweepPlansOnFreshSnapshotNotStaleOne(t *testing.T) {
	gib := int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": 32 * gib, "memory_available_bytes": 30 * gib}})
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"mid.gguf": 6 * gib}, hw)
	stale, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": 32 * gib, "memory_available_bytes": 2 * gib}})
	s.mu.Lock()
	s.device.Snapshot = stale
	s.mu.Unlock()
	f := newFakeSweepTarget()
	s.sweepTarget = f
	rec, apiErr := s.StartSweep(context.Background(), SweepStartRequest{
		Base: StandaloneStartRequest{Model: "mid.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}},
	})
	if apiErr != nil {
		t.Fatalf("stale snapshot blocked a fitting sweep: %v", apiErr)
	}
	s.waitSweepDone()
	if got, _ := s.LoadSweep(rec.ID); got.Items[0].Status != SweepItemDone {
		t.Fatalf("item %+v", got.Items[0])
	}
}

func TestSweepCancelDuringCompletenessCheckIsCancelled(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.completeErr = Err("run_unreadable")
	f.onComplete = func() { _ = env.s.CancelSweep("checking") }
	rec := sweepRunnerRecord("checking", 1000, 2000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/sealed"
	env.s.sweepTarget = f
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "checking", false); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, env.s.sweepDone)
	got, _ := env.s.LoadSweep("checking")
	if got.State != SweepStateCancelled || got.Items[0].Status != SweepItemSkipped || got.Items[1].Status != SweepItemSkipped {
		t.Fatalf("cancel during check %+v", got)
	}
}
