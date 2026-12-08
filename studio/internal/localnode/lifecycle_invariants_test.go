package localnode

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestCLIServiceAndJobSurviveStudioDisconnect(t *testing.T) {
	dir := shortTempDir(t)
	d, err := Start(Config{StateDir: dir})
	if err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() { _ = d.Close() }()

	ctx := context.Background()
	cli := mustDial(t, d.SocketPath())
	if _, err := cli.RegisterClient(ctx, "cli-1", ClientKindCLI); err != nil {
		t.Fatalf("register cli: %v", err)
	}
	cliSvc, err := cli.StartService(ctx, helperStartParams(t, "svc-cli", RetentionKeepOnExit, false))
	if err != nil {
		t.Fatalf("start cli service: %v", err)
	}
	cleanupProcess(t, cliSvc.PID, cliSvc.StartTicks)

	if _, err := cli.EnqueueJob(ctx, "job-cli", ""); err != nil {
		t.Fatalf("enqueue cli job: %v", err)
	}
	if _, err := cli.ClientDisconnect(ctx, "cli-1", false); err != nil {
		t.Fatalf("cli disconnect: %v", err)
	}
	_ = cli.Close()

	studio := mustDial(t, d.SocketPath())
	if _, err := studio.RegisterClient(ctx, "studio-1", ClientKindStudio); err != nil {
		t.Fatalf("register studio: %v", err)
	}
	studioSvc, err := studio.StartService(ctx, helperStartParams(t, "svc-studio", RetentionStopWithOwner, true))
	if err != nil {
		t.Fatalf("start studio service: %v", err)
	}
	cleanupProcess(t, studioSvc.PID, studioSvc.StartTicks)

	if _, err := studio.EnqueueJob(ctx, "job-studio", ""); err != nil {
		t.Fatalf("enqueue studio job: %v", err)
	}

	disc, err := studio.ClientDisconnect(ctx, "studio-1", true)
	if err != nil {
		t.Fatalf("studio disconnect: %v", err)
	}
	if len(disc.StoppedServiceIDs) != 1 || disc.StoppedServiceIDs[0] != "svc-studio" {
		t.Fatalf("expected only svc-studio stopped, got %+v", disc.StoppedServiceIDs)
	}
	if len(disc.CancelledJobIDs) != 1 || disc.CancelledJobIDs[0] != "job-studio" {
		t.Fatalf("expected only job-studio cancelled, got %+v", disc.CancelledJobIDs)
	}
	waitProcessGone(t, studioSvc.PID, studioSvc.StartTicks, 3*time.Second)

	// CLI service MUST retain exact PID and CLI job MUST remain queued.
	assertProcessAlive(t, cliSvc.PID, cliSvc.StartTicks)
	services, err := studio.ListServices(ctx)
	if err != nil {
		t.Fatalf("list services: %v", err)
	}
	var gotCLI ServiceRecord
	for _, s := range services {
		if s.ServiceID == "svc-cli" {
			gotCLI = s
		}
	}
	if gotCLI.PID != cliSvc.PID || gotCLI.StartTicks != cliSvc.StartTicks || gotCLI.State != ServiceStateRunning {
		t.Fatalf("cli service altered after studio disconnect: %+v", gotCLI)
	}

	jobs, err := studio.ListJobs(ctx)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	jobStates := make(map[string]string, len(jobs))
	for _, j := range jobs {
		jobStates[j.JobID] = j.State
	}
	if jobStates["job-cli"] != JobStateQueued || jobStates["job-studio"] != JobStateCancelled {
		t.Fatalf("unexpected job states: %+v", jobStates)
	}

	if _, err := studio.StopService(ctx, "svc-cli"); err != nil {
		t.Fatalf("cleanup stop svc-cli: %v", err)
	}
	waitProcessGone(t, cliSvc.PID, cliSvc.StartTicks, 3*time.Second)
}

func TestSharedLeaseGracefulEOFAndConcurrentRace(t *testing.T) {
	t.Run("GracefulLastLeaseStops", func(t *testing.T) {
		dir := shortTempDir(t)
		d, err := Start(Config{StateDir: dir})
		if err != nil {
			t.Fatalf("start daemon: %v", err)
		}
		defer func() { _ = d.Close() }()

		ctx := context.Background()
		owner := mustDial(t, d.SocketPath())
		peer := mustDial(t, d.SocketPath())
		if _, err := owner.RegisterClient(ctx, "studio-1", ClientKindStudio); err != nil {
			t.Fatalf("register owner: %v", err)
		}
		if _, err := peer.RegisterClient(ctx, "cli-1", ClientKindCLI); err != nil {
			t.Fatalf("register peer: %v", err)
		}

		svc, err := owner.StartService(ctx, helperStartParams(t, "svc-shared", RetentionStopWithOwner, true))
		if err != nil {
			t.Fatalf("start shared service: %v", err)
		}
		cleanupProcess(t, svc.PID, svc.StartTicks)

		if _, err := peer.AcquireLease(ctx, "svc-shared"); err != nil {
			t.Fatalf("acquire peer lease: %v", err)
		}
		disc, err := owner.ClientDisconnect(ctx, "studio-1", true)
		if err != nil {
			t.Fatalf("owner disconnect: %v", err)
		}
		if len(disc.StoppedServiceIDs) != 0 {
			t.Fatalf("service stopped while peer still holds lease: %+v", disc.StoppedServiceIDs)
		}
		assertProcessAlive(t, svc.PID, svc.StartTicks)

		rel, err := peer.ReleaseLease(ctx, "svc-shared")
		if err != nil || !rel.Stopped {
			t.Fatalf("expected last lease release to stop service, got rel=%+v err=%v", rel, err)
		}
		waitProcessGone(t, svc.PID, svc.StartTicks, 3*time.Second)
	})

	t.Run("UnexpectedEOFLastLeaseStops", func(t *testing.T) {
		dir := shortTempDir(t)
		d, err := Start(Config{StateDir: dir})
		if err != nil {
			t.Fatalf("start daemon: %v", err)
		}
		defer func() { _ = d.Close() }()

		ctx := context.Background()
		owner := mustDial(t, d.SocketPath())
		peer := mustDial(t, d.SocketPath())
		if _, err := owner.RegisterClient(ctx, "studio-eof", ClientKindStudio); err != nil {
			t.Fatalf("register owner: %v", err)
		}
		if _, err := peer.RegisterClient(ctx, "cli-eof", ClientKindCLI); err != nil {
			t.Fatalf("register peer: %v", err)
		}

		svc, err := owner.StartService(ctx, helperStartParams(t, "svc-eof", RetentionStopWithOwner, true))
		if err != nil {
			t.Fatalf("start service: %v", err)
		}
		cleanupProcess(t, svc.PID, svc.StartTicks)

		if _, err := peer.AcquireLease(ctx, "svc-eof"); err != nil {
			t.Fatalf("acquire peer lease: %v", err)
		}
		// Abruptly close owner socket without ClientDisconnect.
		_ = owner.Close()
		time.Sleep(100 * time.Millisecond)
		assertProcessAlive(t, svc.PID, svc.StartTicks)

		// Abruptly close last lease holder socket -> service must stop cleanly.
		_ = peer.Close()
		waitProcessGone(t, svc.PID, svc.StartTicks, 3*time.Second)
	})

	t.Run("ConcurrentOwnerDisconnectAndPeerRelease", func(t *testing.T) {
		dir := shortTempDir(t)
		d, err := Start(Config{StateDir: dir})
		if err != nil {
			t.Fatalf("start daemon: %v", err)
		}
		defer func() { _ = d.Close() }()

		ctx := context.Background()
		owner := mustDial(t, d.SocketPath())
		peer := mustDial(t, d.SocketPath())
		if _, err := owner.RegisterClient(ctx, "studio-race", ClientKindStudio); err != nil {
			t.Fatalf("register owner: %v", err)
		}
		if _, err := peer.RegisterClient(ctx, "cli-race", ClientKindCLI); err != nil {
			t.Fatalf("register peer: %v", err)
		}

		svc, err := owner.StartService(ctx, helperStartParams(t, "svc-race-lease", RetentionStopWithOwner, true))
		if err != nil {
			t.Fatalf("start service: %v", err)
		}
		cleanupProcess(t, svc.PID, svc.StartTicks)
		if _, err := peer.AcquireLease(ctx, "svc-race-lease"); err != nil {
			t.Fatalf("acquire peer lease: %v", err)
		}

		goCh := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-goCh
			_, _ = owner.ClientDisconnect(ctx, "studio-race", true)
		}()
		go func() {
			defer wg.Done()
			<-goCh
			_, _ = peer.ReleaseLease(ctx, "svc-race-lease")
		}()
		close(goCh)
		wg.Wait()

		waitProcessGone(t, svc.PID, svc.StartTicks, 3*time.Second)
	})
}
