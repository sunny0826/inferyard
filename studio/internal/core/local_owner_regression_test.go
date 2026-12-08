package core

import (
	"context"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/localnode"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStageBCLIWriteVisibleToPollRuntimeDelta(t *testing.T) {
	bin, stateDir, lockDir := buildStageBInferyardd(t), stageBShortTempDir(t), t.TempDir()
	sockPath := filepath.Join(stateDir, localnode.DefaultSocketName)
	svc, _ := newStageBDaemonService(t, localnode.DialConfig{
		StateDir: stateDir, SocketPath: sockPath, HostLockDir: lockDir, DaemonBinary: bin,
	})

	_, cursor0, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	idle, err := svc.PollRuntimeDelta(LocalNodeID, cursor0)
	must(t, err)
	if idle.Changed {
		t.Fatalf("expected Changed=false before CLI write, got %+v", idle)
	}

	mustRunInferyarddJSON(t, bin, nil, "job", "enqueue", "--socket", sockPath, "--id", "job-cli-delta")
	delta, err := svc.PollRuntimeDelta(LocalNodeID, cursor0)
	must(t, err)
	if !delta.Changed || delta.NextCursor <= cursor0 || delta.Snapshot == nil {
		t.Fatalf("expected PollRuntimeDelta to observe CLI job enqueue: cursor0=%d delta=%+v", cursor0, delta)
	}
	if tk, ok := findSliceTask(*delta.Snapshot, "job-cli-delta"); !ok || tk.State != localnode.JobStateQueued || !tk.Queued {
		t.Fatalf("delta snapshot missing job-cli-delta: %+v", delta.Snapshot.Tasks)
	}
	fresh, _, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	if !reflect.DeepEqual(*delta.Snapshot, fresh) {
		t.Fatalf("delta snapshot drifted from fresh ReadNodeRuntime:\ndelta=%+v\nfresh=%+v", *delta.Snapshot, fresh)
	}

	idleAfter, err := svc.PollRuntimeDelta(LocalNodeID, delta.NextCursor)
	must(t, err)
	if idleAfter.Changed {
		t.Fatalf("expected Changed=false after consuming CLI job delta, got %+v", idleAfter)
	}

	testExe, err := os.Executable()
	must(t, err)
	var cliSvc localnode.ServiceRecord
	mustRunInferyarddJSON(t, bin, &cliSvc, stageBCLIStartArgs(sockPath, "svc-cli-delta", testExe, localnode.RetentionKeepOnExit)...)
	registerStageBCleanup(t, cliSvc.PID, cliSvc.StartTicks, false)

	svcDelta, err := svc.PollRuntimeDelta(LocalNodeID, delta.NextCursor)
	must(t, err)
	if !svcDelta.Changed || svcDelta.NextCursor <= delta.NextCursor || svcDelta.Snapshot == nil {
		t.Fatalf("expected PollRuntimeDelta to observe CLI service start: delta=%+v", svcDelta)
	}
	if got, ok := findSliceService(*svcDelta.Snapshot, "svc-cli-delta"); !ok || got.Pid != cliSvc.PID {
		t.Fatalf("delta snapshot missing svc-cli-delta: %+v", svcDelta.Snapshot.Services)
	}
	mustRunInferyarddJSON(t, bin, nil, "service", "stop", "--socket", sockPath, "--id", "svc-cli-delta")
	mustWaitStageBGone(t, cliSvc.PID, cliSvc.StartTicks)
}

func TestStageBShutdownPropagatesErrorWhenDaemonRestarted(t *testing.T) {
	t.Run("DaemonRestartedDisconnectFails", func(t *testing.T) {
		bin, stateDir, lockDir, ctx := buildStageBInferyardd(t), stageBShortTempDir(t), t.TempDir(), context.Background()
		sockPath := filepath.Join(stateDir, localnode.DefaultSocketName)
		dialCfg := localnode.DialConfig{StateDir: stateDir, SocketPath: sockPath, HostLockDir: lockDir, DaemonBinary: bin}

		svc1, status1 := newStageBDaemonService(t, dialCfg)
		if _, apiErr := svc1.EnqueueLocalOwnedJob(ctx, "job-studio-orphaned"); apiErr != nil {
			t.Fatalf("EnqueueLocalOwnedJob: %v", apiErr)
		}

		// Kill daemon #1 and start fresh daemon #2 so svc1's existing UDS connection breaks.
		must(t, proctree.SignalPID(status1.PID, os.Kill))
		mustWaitStageBGone(t, status1.PID, status1.StartTicks)

		svc2, status2 := newStageBDaemonService(t, dialCfg)
		if status2.PID == status1.PID {
			t.Fatalf("expected restarted daemon PID != %d", status1.PID)
		}

		// Studio #1's shutdown MUST propagate the disconnect error instead of returning false nil.
		if err := svc1.ShutdownWithOptions(ctx, true); err == nil {
			t.Fatal("expected non-nil ShutdownWithOptions error after daemon restart, got nil")
		}

		jobs, apiErr := svc2.ListLocalOwnedJobs(ctx)
		if apiErr != nil || len(jobs) != 1 || jobs[0].JobID != "job-studio-orphaned" || jobs[0].State != localnode.JobStateQueued {
			t.Fatalf("expected restarted daemon to still hold queued job-studio-orphaned, got %+v err=%v", jobs, apiErr)
		}
	})

	t.Run("FailedServiceStopOnDisconnectFailsShutdown", func(t *testing.T) {
		stateDir, ctx := stageBShortTempDir(t), context.Background()
		var corruptReads atomic.Bool
		d, err := localnode.Start(localnode.Config{
			StateDir: stateDir,
			ProcessOps: localnode.ProcessOps{
				ReadTicks: func(pid int64) (int64, error) {
					if realTicks, readErr := proctree.StartTicks(pid); readErr != nil || !corruptReads.Load() {
						return realTicks, readErr
					}
					return 0, os.ErrPermission
				},
			},
		})
		must(t, err)
		t.Cleanup(func() { _ = d.Close() })

		svc := newStageBService(t, localnode.DialConfig{StateDir: stateDir, SocketPath: d.SocketPath()})
		started := mustStartStageBService(t, svc, "svc-unstop-shutdown", localnode.RetentionStopWithOwner)

		corruptReads.Store(true)
		err = svc.ShutdownWithOptions(ctx, true)
		if err == nil || !strings.Contains(err.Error(), "svc-unstop-shutdown") {
			t.Fatalf("expected ShutdownWithOptions error naming failed service, got %v", err)
		}
		assertStageBAlive(t, started.PID, started.StartTicks)
	})
}

func TestStageBStoppedDaemonRecordDoesNotShadowActiveCoreService(t *testing.T) {
	// Unit-level guarantee on mergeLocalOwnedServices.
	coreActive := []EngineState{{
		ServiceID: "svc-x",
		State:     "running",
		Pid:       4242,
		Local:     true,
		Origin:    EngineOriginStandalone,
	}}
	daemonStopped := []localnode.ServiceRecord{{
		ServiceID: "svc-x",
		State:     localnode.ServiceStateStopped,
		PID:       1111,
	}}
	merged := mergeLocalOwnedServices(coreActive, daemonStopped)
	if len(merged) != 1 || merged[0].ServiceID != "svc-x" || merged[0].Pid != 4242 || merged[0].State != "running" {
		t.Fatalf("stopped daemon record shadowed active core service: %+v", merged)
	}

	// End-to-end guarantee via ReadNodeRuntime with real localnode daemon SQLite row.
	stateDir, ctx := stageBShortTempDir(t), context.Background()
	d, err := localnode.Start(localnode.Config{StateDir: stateDir})
	must(t, err)
	t.Cleanup(func() { _ = d.Close() })

	svc := newStageBService(t, localnode.DialConfig{StateDir: stateDir, SocketPath: d.SocketPath()})
	rec := mustStartStageBService(t, svc, "svc-x", localnode.RetentionKeepOnExit)
	if stopped, apiErr := svc.StopLocalOwnedService(ctx, "svc-x"); apiErr != nil || stopped.State != localnode.ServiceStateStopped {
		t.Fatalf("stop daemon svc-x: rec=%+v err=%v", stopped, apiErr)
	}
	mustWaitStageBGone(t, rec.PID, rec.StartTicks)

	svc.mu.Lock()
	svc.services["svc-x"] = &engineEntry{
		state: EngineState{
			ServiceID: "svc-x",
			State:     "running",
			Pid:       9876,
			Local:     true,
			Origin:    EngineOriginStandalone,
		},
		done: make(chan struct{}),
	}
	close(svc.services["svc-x"].done)
	svc.mu.Unlock()

	slice, _, err := svc.ReadNodeRuntime(LocalNodeID)
	must(t, err)
	count := 0
	var got EngineState
	for _, s := range slice.Services {
		if s.ServiceID == "svc-x" {
			count++
			got = s
		}
	}
	if count != 1 || got.State != "running" || got.Pid != 9876 {
		t.Fatalf("expected active in-process core service svc-x (count=1, pid=9876), got count=%d svc=%+v all=%+v", count, got, slice.Services)
	}
}
