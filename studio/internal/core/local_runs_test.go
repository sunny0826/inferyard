package core

import (
	"context"
	"os"
	"reflect"
	"runtime"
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
			if failure != nil {
				t.Fatal(failure)
			}
			for _, task := range f.done(t, tasks) {
				if task.State != "done" || task.Exit.ExitCode != 0 {
					t.Fatalf("%+v", task)
				}
			}
			f.mu.Lock()
			pids := append([]int64{}, f.bindPIDs...)
			bundles := append([]string{}, f.runBundles...)
			f.mu.Unlock()
			if len(pids) != 2 || pids[0] != pids[1] || !reflect.DeepEqual(bundles, []string{"zh-core", "zh-svg-pelican"}) {
				t.Fatalf("expected same owned engine pid reused across group bundles, got pids=%v bundles=%v", pids, bundles)
			}
			if f.s.Engine().Pid != pids[0] {
				t.Fatal(f.s.Engine())
			}

			// Starting a new benchmark group must hand off cleanly by terminating the previous group's engine.
			nextTasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{
				Candidates:        []CandidateRun{f.candidates[0]},
				AllowSingleBundle: true,
			})
			if failure != nil {
				t.Fatal(failure)
			}
			for _, task := range f.done(t, nextTasks) {
				if task.State != "done" || task.Exit.ExitCode != 0 {
					t.Fatalf("%+v", task)
				}
			}
			f.mu.Lock()
			allPIDs := append([]int64{}, f.bindPIDs...)
			f.mu.Unlock()
			if len(allPIDs) != 3 || allPIDs[2] == pids[0] {
				t.Fatalf("expected fresh engine pid for new group, got %v", allPIDs)
			}
			if _, err := processStartTicks(pids[0]); !os.IsNotExist(err) {
				t.Fatal("first group service survived cross-group handoff", err)
			}
			if f.s.Engine().Pid != allPIDs[2] {
				t.Fatal(f.s.Engine())
			}
		})
	}
}

func TestLocalQueueLMStudioRequiresFreshExternalIdentity(t *testing.T) {
	f := newLocalQueueFixture(t, "lmstudio")
	initial := &EngineState{Pid: 4001, Endpoint: f.endpoint}
	tasks, failure := f.s.StartCandidateRuns(CandidateRunsRequest{Candidates: f.candidates, ExistingService: initial})
	if failure != nil {
		t.Fatal(failure)
	}
	wait(t, func() bool { v, _ := f.s.RunDetail(tasks[1].TaskId); return v.Task.AwaitingService })
	if failure := f.s.BindCandidateService(tasks[1].TaskId, 4001, f.endpoint); failure == nil || failure.Code != "local_engine_service_reused" {
		t.Fatal(failure)
	}
	v, _ := f.s.RunDetail(tasks[1].TaskId)
	if !v.Task.AwaitingService {
		t.Fatal("invalid binding consumed waiting state")
	}
	if failure := f.s.BindCandidateService(tasks[1].TaskId, 4002, f.endpoint); failure != nil {
		t.Fatal(failure)
	}
	for _, task := range f.done(t, tasks) {
		if task.State != "done" {
			t.Fatalf("%+v", task)
		}
	}
	f.mu.Lock()
	pids := append([]int64{}, f.bindPIDs...)
	f.mu.Unlock()
	if !reflect.DeepEqual(pids, []int64{4001, 4002}) {
		t.Fatal(pids)
	}
	if f.s.engine != nil || f.s.orphan != nil {
		t.Fatal("external service became owned")
	}
	if failure := f.s.stopEngineForHandoff(context.Background()); failure != nil {
		t.Fatal(failure)
	}
}
