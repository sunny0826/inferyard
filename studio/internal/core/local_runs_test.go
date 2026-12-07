package core

import (
	"context"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/inferyard"
	"os"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func TestLocalQueueReusesOwnedEngineWithinGroupAndHandoffsAcrossGroups(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local process isolation is unavailable on Windows")
	}
	for _, family := range []string{"llama-cpp", "mlx-lm", "polystrata"} {
		t.Run(family, func(t *testing.T) {
			f := newLocalQueueFixture(t, family)
			tasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{Candidates: f.candidates})
			mustAPI(t, failure)
			for _, task := range f.done(t, tasks) {
				if task.State != "done" || task.Exit.ExitCode != 0 {
					t.Fatalf("%+v", task)
				}
			}
			f.mu.Lock()
			pids, bundles := slices.Clone(f.bindPIDs), slices.Clone(f.runBundles)
			f.mu.Unlock()
			if len(pids) != 2 || pids[0] != pids[1] || !reflect.DeepEqual(bundles, []string{"zh-core", "zh-svg-pelican"}) || f.s.Engine().Pid != pids[0] {
				t.Fatalf("expected same owned engine pid reused across group bundles, got pids=%v bundles=%v eng=%+v", pids, bundles, f.s.Engine())
			}

			nextTasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{Candidates: []CandidateRun{f.candidates[0]}, AllowSingleBundle: true})
			mustAPI(t, failure)
			for _, task := range f.done(t, nextTasks) {
				if task.State != "done" || task.Exit.ExitCode != 0 {
					t.Fatalf("%+v", task)
				}
			}
			f.mu.Lock()
			allPIDs := slices.Clone(f.bindPIDs)
			f.mu.Unlock()
			if len(allPIDs) != 3 || allPIDs[2] == pids[0] || f.s.Engine().Pid != allPIDs[2] {
				t.Fatalf("expected fresh engine pid for new group, got %v eng=%+v", allPIDs, f.s.Engine())
			}
			if _, err := proctree.StartTicks(pids[0]); !os.IsNotExist(err) {
				t.Fatal("first group service survived cross-group handoff", err)
			}
		})
	}
}

func TestLocalQueueLMStudioRequiresFreshExternalIdentity(t *testing.T) {
	f := newLocalQueueFixture(t, "lmstudio")
	tasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{
		Candidates: f.candidates, ExistingService: &EngineState{Pid: 4001, Endpoint: f.endpoint},
	})
	mustAPI(t, failure)
	wait(t, func() bool { v, _ := f.s.RunDetail(tasks[1].TaskId); return v.Task.AwaitingService })
	if failure := f.s.BindCandidateService(tasks[1].TaskId, 4001, f.endpoint); failure == nil || failure.Code != "local_engine_service_reused" {
		t.Fatal(failure)
	}
	if v, _ := f.s.RunDetail(tasks[1].TaskId); !v.Task.AwaitingService {
		t.Fatal("invalid binding consumed waiting state")
	}
	mustAPI(t, f.s.BindCandidateService(tasks[1].TaskId, 4002, f.endpoint))
	for _, task := range f.done(t, tasks) {
		if task.State != "done" {
			t.Fatalf("%+v", task)
		}
	}
	f.mu.Lock()
	pids := slices.Clone(f.bindPIDs)
	f.mu.Unlock()
	if !reflect.DeepEqual(pids, []int64{4001, 4002}) || f.s.engine != nil || f.s.orphan != nil {
		t.Fatalf("unexpected pids=%v engine=%v orphan=%v", pids, f.s.engine, f.s.orphan)
	}
	mustAPI(t, f.s.stopEngineForHandoff(context.Background()))
}

func writeDirtyHostMarker(t *testing.T, path string, dirty bool, token string, pid, ticks, workerPID, workerTicks int64) {
	t.Helper()
	doc := map[string]any{
		"schema_version": 1, "dirty": dirty, "dirty_token": token,
		"run_id": "20261124T074759Z-prev", "kind": "run", "endpoint": "http://127.0.0.1:53050",
		"server_pid": pid, "process_start_ticks": ticks,
	}
	if workerPID > 0 {
		doc["local_service"] = map[string]any{
			"definition": "local-host-service.v1", "scope_sha256": "5eb0ffd86be23c6d0ce1d2e10d1e01e5b356cbc2a11e84fd5f5f6ef943cb416a",
			"service": map[string]any{
				"pid": pid, "start_ticks": ticks,
				"workers": []map[string]any{{"pid": workerPID, "start_ticks": workerTicks}},
			},
		}
	}
	mustWriteJSON(t, path, doc, 0o600)
}

func TestWithDirtyRecoveryArgsSafetyBoundaries(t *testing.T) {
	s := testService(t, nil)
	live := map[int64]int64{}
	s.identityReader = func(pid int64) (int64, error) {
		if ticks, ok := live[pid]; ok {
			return ticks, nil
		}
		return 0, os.ErrNotExist
	}
	base := []string{"run", "--config", "/tmp/config.toml"}
	want := []string{"run", "--config", "/tmp/config.toml", "--recovery-confirm", "tok-dirty", "--recovery-note", studioDirtyRecoveryNote}

	writeDirtyHostMarker(t, s.hostStatePath, false, "tok-clean", 100, 1000, 0, 0)
	if got := s.withDirtyRecoveryArgs(base, 200, 2000); !slices.Equal(got, base) {
		t.Fatalf("unexpected recovery args on clean marker: %v", got)
	}

	writeDirtyHostMarker(t, s.hostStatePath, true, "tok-dirty", 100, 1000, 101, 1001)
	if got := s.withDirtyRecoveryArgs(base, 200, 2000); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := s.withDirtyRecoveryArgs(base, 100, 1000); !slices.Equal(got, base) {
		t.Fatalf("must not append recovery for same process: %v", got)
	}
	live[100] = 1000
	if got := s.withDirtyRecoveryArgs(base, 200, 2000); !slices.Equal(got, base) {
		t.Fatalf("must not append recovery while old server alive: %v", got)
	}
	delete(live, 100)
	live[101] = 1001
	if got := s.withDirtyRecoveryArgs(base, 200, 2000); !slices.Equal(got, base) {
		t.Fatalf("must not append recovery while old worker alive: %v", got)
	}
	live[101] = 9999
	if got := s.withDirtyRecoveryArgs(base, 200, 2000); !slices.Equal(got, want) {
		t.Fatalf("expected recovery when old PID has new start_ticks, got %v", got)
	}
}

func TestLocalQueueAutoRecoversDirtyHostOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local process isolation is unavailable on Windows")
	}
	f := newLocalQueueFixture(t, "polystrata")
	writeDirtyHostMarker(t, f.s.hostStatePath, true, "tok-polystrata-cancel", 999991, 888881, 999992, 888882)

	var recordedRunArgs [][]string
	f.s.wrapExec(func(origExec Executor) Executor {
		return func(ctx context.Context, bin string, args ...string) (inferyard.Execution, error) {
			if len(args) > 0 && args[0] == "run" {
				f.mu.Lock()
				recordedRunArgs = append(recordedRunArgs, slices.Clone(args))
				f.mu.Unlock()
				if slices.Contains(args, "--recovery-confirm") {
					writeDirtyHostMarker(t, f.s.hostStatePath, false, "tok-polystrata-cancel", 999991, 888881, 0, 0)
				}
			}
			return origExec(ctx, bin, args...)
		}
	})

	tasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{Candidates: f.candidates})
	mustAPI(t, failure)
	for _, task := range f.done(t, tasks) {
		if task.State != "done" || task.Exit.ExitCode != 0 {
			t.Fatalf("%+v", task)
		}
	}
	wantTail := []string{"--recovery-confirm", "tok-polystrata-cancel", "--recovery-note", studioDirtyRecoveryNote}
	if len(recordedRunArgs) != 2 || !reflect.DeepEqual(recordedRunArgs[0][len(recordedRunArgs[0])-4:], wantTail) ||
		slices.Contains(recordedRunArgs[1], "--recovery-confirm") {
		t.Fatalf("unexpected run args: %v", recordedRunArgs)
	}
}
