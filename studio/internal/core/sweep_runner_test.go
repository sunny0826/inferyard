package core

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"
)

type fakeSweepTarget struct {
	mu                sync.Mutex
	startErr          map[int64]*ApiError
	readyErr          map[int64]*ApiError
	runFail           map[int64]bool
	stopErr           map[int64]*ApiError
	resumeErr         *ApiError
	block             bool
	active, maxActive int
	started, stopped  []string
	resumed, fresh    []string
	tasks             map[string]*RunTask
	runStarted        chan string
}

func newFakeSweepTarget() *fakeSweepTarget {
	return &fakeSweepTarget{startErr: map[int64]*ApiError{}, readyErr: map[int64]*ApiError{}, runFail: map[int64]bool{},
		stopErr: map[int64]*ApiError{}, tasks: map[string]*RunTask{}, runStarted: make(chan string, 16)}
}

func fakeServiceID(ctx int64) string { return fmt.Sprintf("svc-%d", ctx) }

func fakeContext(serviceID string) int64 {
	n, _ := strconv.ParseInt(serviceID[len("svc-"):], 10, 64)
	return n
}

func (f *fakeSweepTarget) StartService(_ context.Context, _ string, req StandaloneStartRequest) (EngineState, []string, *ApiError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.startErr[req.ContextSize]; err != nil {
		return EngineState{}, nil, err
	}
	f.active++
	f.maxActive = max(f.maxActive, f.active)
	id := fakeServiceID(req.ContextSize)
	f.started = append(f.started, id)
	return EngineState{ServiceID: id, State: "starting", Pid: 100, Endpoint: "http://127.0.0.1:9"}, []string{"llama-server", "-c", strconv.FormatInt(req.ContextSize, 10)}, nil
}

func (f *fakeSweepTarget) WaitReady(_ context.Context, serviceID string) (EngineState, *ApiError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.readyErr[fakeContext(serviceID)]; err != nil {
		return EngineState{}, err
	}
	return EngineState{ServiceID: serviceID, State: "running", Pid: 100, Endpoint: "http://127.0.0.1:9"}, nil
}

func (f *fakeSweepTarget) LogTail(string) []string { return []string{"oom"} }

func (f *fakeSweepTarget) newTask(svc EngineState) string {
	ctx := fakeContext(svc.ServiceID)
	id := "task-" + svc.ServiceID
	task := &RunTask{TaskId: id, State: "done", RunPath: ptr("/runs/" + svc.ServiceID), RunId: ptr("run-" + svc.ServiceID),
		Exit: &RunExit{ExitCode: 0, Completeness: ptr("complete")}, Exclusivity: "exclusive"}
	if f.block {
		task.State = "running"
	}
	if f.runFail[ctx] {
		task.State, task.Error = "failed", Err("cli_error")
	}
	f.tasks[id] = task
	f.runStarted <- id
	return id
}

func (f *fakeSweepTarget) StartRun(_ context.Context, _ string, svc EngineState, _ StandaloneStartRequest, _ string) (string, *ApiError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fresh = append(f.fresh, svc.ServiceID)
	return f.newTask(svc), nil
}

func (f *fakeSweepTarget) ResumeRun(_ string, svc EngineState, runPath string) (string, *ApiError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumed = append(f.resumed, runPath)
	if f.resumeErr != nil {
		return "", f.resumeErr
	}
	return f.newTask(svc), nil
}

func (f *fakeSweepTarget) RunTask(id string) (RunTask, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	task, ok := f.tasks[id]
	if !ok {
		return RunTask{}, false
	}
	return *task, true
}

func (f *fakeSweepTarget) CancelRun(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if task, ok := f.tasks[id]; ok {
		task.State = "cancelled"
	}
}

func (f *fakeSweepTarget) Report(runPath string) (string, ReportCompareMetrics, *ApiError) {
	return "/reports" + runPath, ReportCompareMetrics{Passed: ptr(int64(97)), DecodeTokensPerSecond: ptr(40.0)}, nil
}

func (f *fakeSweepTarget) StopService(_ context.Context, serviceID string) *ApiError {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active--
	f.stopped = append(f.stopped, serviceID)
	return f.stopErr[fakeContext(serviceID)]
}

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
	if apiErr := s.claimSweep(rec.ID); apiErr != nil {
		t.Fatal(apiErr)
	}
	if apiErr := s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	s.launchSweep(rec)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepDone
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

func TestSweepRunnerInterruptedThenContinueResumes(t *testing.T) {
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
	if len(f.resumed) != 1 || f.resumed[0] != "/runs/svc-1000" || len(f.fresh) != 2 {
		t.Fatalf("resume %v fresh %v", f.resumed, f.fresh)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "resume", false); apiErr == nil {
		t.Fatal("completed sweep continued")
	}
}

func TestSweepRunnerRerunsWhenNotResumable(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.resumeErr = Conflict("not_resumable")
	rec := sweepRunnerRecord("rerun", 1000)
	rec.State, rec.Items[0].Status, rec.Items[0].RunPath = SweepStateInterrupted, SweepItemRunning, "/runs/old"
	env.s.sweepTarget = f
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := env.s.ContinueSweep(context.Background(), "rerun", false); apiErr != nil {
		t.Fatal(apiErr)
	}
	waitSweepDone(t, env.s.sweepDone)
	got, _ := env.s.LoadSweep("rerun")
	if got.Items[0].Status != SweepItemDone || got.Items[0].RunPath != "/runs/svc-1000" || len(f.resumed) != 1 || len(f.fresh) != 1 {
		t.Fatalf("rerun %+v resumed %v fresh %v", got.Items[0], f.resumed, f.fresh)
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
	if apiErr := env.s.claimSweep("hold"); apiErr != nil {
		t.Fatal(apiErr)
	}
	defer env.s.releaseSweep("hold")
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
	if apiErr := env.s.sweepPreflight(true); apiErr == nil || apiErr.Details["reason"] != "sweep_active" {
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
	apiErr := env.s.sweepPreflight(false)
	if apiErr == nil || apiErr.Details["reason"] != "sweep_services_running" {
		t.Fatalf("preflight %v", apiErr)
	}
	if ids, _ := apiErr.Details["services"].([]string); len(ids) != 1 || ids[0] != "busy" {
		t.Fatalf("services %v", apiErr.Details["services"])
	}
	if apiErr := env.s.sweepPreflight(true); apiErr != nil {
		t.Fatalf("stop-confirmed preflight %v", apiErr)
	}
}

func TestLocalSweepTargetStartsWithoutSavingPreset(t *testing.T) {
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"tiny.gguf": 4}, nil)
	if apiErr := s.claimSweep("local"); apiErr != nil {
		t.Fatal(apiErr)
	}
	defer s.releaseSweep("local")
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
	if apiErr := target.StopService(ctx, svc.ServiceID); apiErr != nil {
		t.Fatal(apiErr)
	}
	if st, ok := s.ManagedService(svc.ServiceID); ok && isActiveServiceState(st.State) {
		t.Fatalf("service still active: %+v", st)
	}
}
