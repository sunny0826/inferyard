package localnode

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
)

func TestIdentityUnverifiedRetainsOccupancyAndReverifiesOnStop(t *testing.T) {
	dir := shortTempDir(t)
	var corruptReads atomic.Bool
	var signalCalls atomic.Int32

	d, err := Start(Config{
		StateDir: dir,
		ProcessOps: ProcessOps{
			ReadTicks: func(pid int64) (int64, error) {
				realTicks, readErr := proctree.StartTicks(pid)
				if readErr != nil || !corruptReads.Load() {
					return realTicks, readErr
				}
				return 0, os.ErrPermission
			},
			Signal: func(pid int64, sig os.Signal) error {
				signalCalls.Add(1)
				return proctree.SignalPID(pid, sig)
			},
		},
	})
	if err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() { _ = d.Close() }()

	ctx := context.Background()
	c := mustDial(t, d.SocketPath())
	if _, err := c.RegisterClient(ctx, "studio-1", ClientKindStudio); err != nil {
		t.Fatalf("register: %v", err)
	}
	svc, err := c.StartService(ctx, helperStartParams(t, "svc-unverified", RetentionKeepOnExit, false))
	if err != nil {
		t.Fatalf("start service: %v", err)
	}
	cleanupProcess(t, svc.PID, svc.StartTicks)

	// 1. Unreadable identity -> first StopService fails closed with 0 signals.
	corruptReads.Store(true)
	if _, err := c.StopService(ctx, "svc-unverified"); err == nil || !strings.Contains(err.Error(), ErrIdentityUnverified.Error()) {
		t.Fatalf("first StopService: expected %v, got %v", ErrIdentityUnverified, err)
	}
	if signalCalls.Load() != 0 {
		t.Fatalf("expected 0 signals after first unverified stop, got %d", signalCalls.Load())
	}

	// 2. Occupancy MUST be retained: duplicate same-ID StartService MUST be rejected.
	if dup, err := c.StartService(ctx, helperStartParams(t, "svc-unverified", RetentionKeepOnExit, false)); err == nil || !strings.Contains(err.Error(), ErrIdentityUnverified.Error()) {
		if dup.PID > 0 {
			cleanupProcess(t, dup.PID, dup.StartTicks)
		}
		t.Fatalf("duplicate StartService while identity_unverified: expected %v, got rec=%+v err=%v", ErrIdentityUnverified, dup, err)
	}
	assertProcessAlive(t, svc.PID, svc.StartTicks)

	// 3. Second StopService while still unreadable MUST still fail closed (never silently return nil).
	if _, err := c.StopService(ctx, "svc-unverified"); err == nil || !strings.Contains(err.Error(), ErrIdentityUnverified.Error()) {
		t.Fatalf("second StopService while unreadable: expected %v, got %v", ErrIdentityUnverified, err)
	}
	if signalCalls.Load() != 0 {
		t.Fatalf("expected 0 signals after second unverified stop, got %d", signalCalls.Load())
	}

	// 4. Once identity becomes readable again, StopService re-verifies and stops cleanly.
	corruptReads.Store(false)
	stopped, err := c.StopService(ctx, "svc-unverified")
	if err != nil || stopped.State != ServiceStateStopped {
		t.Fatalf("third StopService after identity recovered: rec=%+v err=%v", stopped, err)
	}
	waitProcessGone(t, svc.PID, svc.StartTicks, 3*time.Second)

	// 5. After clean stop, same-ID StartService is permitted again.
	restarted, err := c.StartService(ctx, helperStartParams(t, "svc-unverified", RetentionKeepOnExit, false))
	if err != nil || restarted.PID <= 0 {
		t.Fatalf("StartService after verified stop failed: rec=%+v err=%v", restarted, err)
	}
	cleanupProcess(t, restarted.PID, restarted.StartTicks)
	_, _ = c.StopService(ctx, "svc-unverified")
	waitProcessGone(t, restarted.PID, restarted.StartTicks, 3*time.Second)
}

func TestCredentialArgumentsRejectedAndChildEnvScrubbed(t *testing.T) {
	dir := shortTempDir(t)
	d, err := Start(Config{StateDir: dir})
	if err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() { _ = d.Close() }()

	ctx := context.Background()
	c := mustDial(t, d.SocketPath())
	if _, err := c.RegisterClient(ctx, "cli-sec", ClientKindCLI); err != nil {
		t.Fatalf("register: %v", err)
	}

	// 1. Credential arguments must be rejected BEFORE spawn, SQLite persistence, or ListServices.
	forbiddenArgCases := [][]string{
		{"--api-key", "supersecret"},
		{"--api-key=supersecret"},
		{"--api-key-file", "/tmp/key"},
		{"--password=hunter2"},
		{"--token", "tok-123"},
		{"-hft", "hf_123"},
		{"--hf-token=hf_123"},
		{"sk-live-123456"},
		{"--endpoint=https://user:pass@example.com/v1"},
	}
	for i, badArgs := range forbiddenArgCases {
		params := helperStartParams(t, "svc-bad-cred", RetentionKeepOnExit, false)
		params.Args = append(params.Args, badArgs...)
		if rec, err := c.StartService(ctx, params); err == nil || !strings.Contains(err.Error(), ErrCredentialArgumentForbidden.Error()) {
			if rec.PID > 0 {
				cleanupProcess(t, rec.PID, rec.StartTicks)
			}
			t.Fatalf("case %d (%v): expected %v, got rec=%+v err=%v", i, badArgs, ErrCredentialArgumentForbidden, rec, err)
		}
	}
	services, err := c.ListServices(ctx)
	if err != nil || len(services) != 0 {
		t.Fatalf("rejected credential starts must not persist rows, got %+v err=%v", services, err)
	}

	// 2. Child process env must scrub secret/loader/URL-credential vars from parent AND params.Env.
	t.Setenv("OPENAI_API_KEY", "sk-parent-secret")
	t.Setenv("HF_TOKEN", "hf-parent-token")
	t.Setenv("INFERYARD_TEST_SAFE_PARENT", "keep-parent-val")

	dumpPath := filepath.Join(t.TempDir(), "child-env.txt")
	params := helperStartParams(t, "svc-env-scrub", RetentionKeepOnExit, false)
	params.Env = append(params.Env,
		"HELPER_ENV_DUMP_FILE="+dumpPath,
		"INFERYARD_TEST_SAFE_CHILD=keep-child-val",
		"EXTRA_API_KEY=drop-extra-key",
		"MY_APP_SECRET=drop-extra-secret",
		"PROXY_URL=https://alice:secret@proxy.local:8080",
	)
	svc, err := c.StartService(ctx, params)
	if err != nil {
		t.Fatalf("start env-scrub child: %v", err)
	}
	cleanupProcess(t, svc.PID, svc.StartTicks)

	var envDump string
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if raw, readErr := os.ReadFile(dumpPath); readErr == nil && len(raw) > 0 {
			envDump = string(raw)
			break
		}
	}
	if envDump == "" {
		t.Fatalf("child did not write env dump at %s", dumpPath)
	}
	for _, forbidden := range []string{
		"OPENAI_API_KEY=",
		"HF_TOKEN=",
		"EXTRA_API_KEY=",
		"MY_APP_SECRET=",
		"PROXY_URL=",
		"sk-parent-secret",
		"hf-parent-token",
	} {
		if strings.Contains(envDump, forbidden) {
			t.Fatalf("scrubbed secret %q leaked into child env", forbidden)
		}
	}
	for _, required := range []string{
		"INFERYARD_TEST_SAFE_PARENT=keep-parent-val",
		"INFERYARD_TEST_SAFE_CHILD=keep-child-val",
	} {
		if !strings.Contains(envDump, required) {
			t.Fatalf("safe env %q missing from child env", required)
		}
	}
	_, _ = c.StopService(ctx, "svc-env-scrub")
	waitProcessGone(t, svc.PID, svc.StartTicks, 3*time.Second)
}

func TestCustomSocketSafetyAndParentDirPermissions(t *testing.T) {
	t.Run("RefusesUnlinkingRegularFile", func(t *testing.T) {
		stateDir := shortTempDir(t)
		regularPath := filepath.Join(shortTempDir(t), "do-not-delete.sock")
		const sentinel = "precious-regular-file"
		if err := os.WriteFile(regularPath, []byte(sentinel), 0o600); err != nil {
			t.Fatalf("write regular file: %v", err)
		}
		if d, err := Start(Config{StateDir: stateDir, SocketPath: regularPath}); err == nil {
			_ = d.Close()
			t.Fatal("expected Start to refuse regular file at --socket path")
		}
		got, err := os.ReadFile(regularPath)
		if err != nil || string(got) != sentinel {
			t.Fatalf("regular file at --socket path was modified or deleted: got=%q err=%v", string(got), err)
		}
	})

	t.Run("PreservesPreexistingExternalParentDirPermissions", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory permissions do not apply on Windows")
		}
		stateDir := shortTempDir(t)
		extDir := shortTempDir(t)
		if err := os.Chmod(extDir, 0o755); err != nil {
			t.Fatalf("chmod extDir 0755: %v", err)
		}
		customSock := filepath.Join(extDir, "custom.sock")
		d, err := Start(Config{StateDir: stateDir, SocketPath: customSock})
		if err != nil {
			t.Fatalf("start daemon with external socket dir: %v", err)
		}
		defer func() { _ = d.Close() }()

		assertModePerm(t, extDir, 0o755)
		assertModePerm(t, stateDir, 0o700)
		assertModePerm(t, customSock, 0o600)
	})

	t.Run("RefusesUnlinkingLiveSocketOutsideStateDir", func(t *testing.T) {
		extDir := shortTempDir(t)
		liveSock := filepath.Join(extDir, "live.sock")
		ln, err := net.Listen("unix", liveSock)
		if err != nil {
			t.Fatalf("listen external unix socket: %v", err)
		}
		defer func() { _ = ln.Close() }()
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		stateDir := shortTempDir(t)
		d, err := Start(Config{StateDir: stateDir, SocketPath: liveSock})
		if !errors.Is(err, ErrAlreadyRunning) {
			if d != nil {
				_ = d.Close()
			}
			t.Fatalf("expected ErrAlreadyRunning for live external socket, got %v", err)
		}

		// Verify external live listener still accepts connections untouched.
		probeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		conn, dialErr := DialTransport(probeCtx, liveSock)
		cancel()
		if dialErr != nil {
			t.Fatalf("live external socket was disrupted: %v", dialErr)
		}
		_ = conn.Close()
	})
}

func TestDuplicateActiveClientIDRejected(t *testing.T) {
	dir := shortTempDir(t)
	d, err := Start(Config{StateDir: dir})
	if err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() { _ = d.Close() }()

	ctx := context.Background()
	c1 := mustDial(t, d.SocketPath())
	if _, err := c1.RegisterClient(ctx, "studio-dup", ClientKindStudio); err != nil {
		t.Fatalf("c1 register: %v", err)
	}
	svc, err := c1.StartService(ctx, helperStartParams(t, "svc-dup", RetentionStopWithOwner, true))
	if err != nil {
		t.Fatalf("c1 start service: %v", err)
	}
	cleanupProcess(t, svc.PID, svc.StartTicks)

	c2 := mustDial(t, d.SocketPath())
	if _, err := c2.RegisterClient(ctx, "studio-dup", ClientKindStudio); err == nil || !strings.Contains(err.Error(), ErrClientIDInUse.Error()) {
		t.Fatalf("expected second live RegisterClient with same ID to fail with %v, got %v", ErrClientIDInUse, err)
	}
	// Closing the rejected connection must NOT touch c1's leases or owned service.
	_ = c2.Close()
	time.Sleep(60 * time.Millisecond)
	assertProcessAlive(t, svc.PID, svc.StartTicks)

	services, err := c1.ListServices(ctx)
	if err != nil || len(services) != 1 || len(services[0].LeaseHolders) != 1 || services[0].LeaseHolders[0] != "studio-dup" {
		t.Fatalf("c1 lease disrupted by rejected duplicate client: %+v err=%v", services, err)
	}

	// Clean disconnect of c1 stops svc-dup and releases studio-dup for a future connection.
	if _, err := c1.ClientDisconnect(ctx, "studio-dup", true); err != nil {
		t.Fatalf("c1 disconnect: %v", err)
	}
	waitProcessGone(t, svc.PID, svc.StartTicks, 3*time.Second)

	c3 := mustDial(t, d.SocketPath())
	if _, err := c3.RegisterClient(ctx, "studio-dup", ClientKindStudio); err != nil {
		t.Fatalf("expected studio-dup reusable after c1 disconnected, got %v", err)
	}
}

func TestClientCallHonorsContextDeadline(t *testing.T) {
	sockPath := filepath.Join(shortTempDir(t), "slow.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen slow socket: %v", err)
	}
	defer func() { _ = ln.Close() }()

	doneServer := make(chan struct{})
	go func() {
		defer close(doneServer)
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var req RPCRequest
		if ReadFrame(conn, &req) != nil {
			return
		}
		time.Sleep(250 * time.Millisecond)
		_ = WriteFrame(conn, okResponse(req.ID, PingResult{PID: 1, DBIntegrity: "ok"}))
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	client, err := Dial(dialCtx, sockPath)
	dialCancel()
	if err != nil {
		t.Fatalf("dial slow server: %v", err)
	}
	defer func() { _ = client.Close() }()

	callCtx, callCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	start := time.Now()
	_, err = client.Ping(callCtx)
	elapsed := time.Since(start)
	callCancel()

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v (elapsed=%v)", err, elapsed)
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("in-flight RPC did not abort promptly on 30ms deadline: elapsed=%v", elapsed)
	}
	// Connection must have been closed so framing cannot desync on future calls.
	if _, err := client.Ping(context.Background()); err == nil {
		t.Fatal("expected subsequent call on timed-out client to fail on closed socket")
	}
	<-doneServer
}

func TestSameIDRestartRefreshesStartedAt(t *testing.T) {
	dir := shortTempDir(t)
	d, err := Start(Config{StateDir: dir})
	if err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() { _ = d.Close() }()

	ctx := context.Background()
	c := mustDial(t, d.SocketPath())
	if _, err := c.RegisterClient(ctx, "studio-restart", ClientKindStudio); err != nil {
		t.Fatalf("register: %v", err)
	}

	first, err := c.StartService(ctx, helperStartParams(t, "svc-restart", RetentionKeepOnExit, false))
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	cleanupProcess(t, first.PID, first.StartTicks)
	if _, err := c.StopService(ctx, "svc-restart"); err != nil {
		t.Fatalf("stop first: %v", err)
	}
	waitProcessGone(t, first.PID, first.StartTicks, 3*time.Second)

	time.Sleep(5 * time.Millisecond)

	second, err := c.StartService(ctx, helperStartParams(t, "svc-restart", RetentionKeepOnExit, false))
	if err != nil {
		t.Fatalf("second start: %v", err)
	}
	cleanupProcess(t, second.PID, second.StartTicks)
	defer func() {
		_, _ = c.StopService(ctx, "svc-restart")
		waitProcessGone(t, second.PID, second.StartTicks, 3*time.Second)
	}()

	t1, err := time.Parse(time.RFC3339Nano, first.CreatedAt)
	if err != nil {
		t.Fatalf("parse first CreatedAt %q: %v", first.CreatedAt, err)
	}
	t2, err := time.Parse(time.RFC3339Nano, second.CreatedAt)
	if err != nil {
		t.Fatalf("parse second CreatedAt %q: %v", second.CreatedAt, err)
	}
	if !t2.After(t1) {
		t.Fatalf("expected restarted CreatedAt (%s) strictly after first (%s)", second.CreatedAt, first.CreatedAt)
	}

	persisted, found, err := d.Store().GetService(ctx, "svc-restart")
	if err != nil || !found || persisted.CreatedAt != second.CreatedAt {
		t.Fatalf("SQLite row did not refresh created_at on same-ID restart: want=%q got=%+v found=%v err=%v", second.CreatedAt, persisted, found, err)
	}
}

func TestUpdateServiceStateIfMatchGuardsAgainstStaleIdentity(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), DefaultDBName))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	now := nowRFC3339()
	oldRec := ServiceRecord{
		ServiceID: "svc-race", OwnerClientID: "cli-1", OwnerKind: ClientKindCLI,
		Cmd: "bin", Args: []string{}, PID: 101, StartTicks: 1001,
		Retention: RetentionKeepOnExit, State: ServiceStateRunning,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.UpsertService(ctx, oldRec); err != nil {
		t.Fatalf("upsert old row: %v", err)
	}

	newRec := oldRec
	newRec.PID = 202
	newRec.StartTicks = 2002
	if err := store.UpsertService(ctx, newRec); err != nil {
		t.Fatalf("upsert new row: %v", err)
	}

	// Late reap/sweep with stale (pid=101, startTicks=1001) MUST NOT overwrite the newer row.
	updated, err := store.UpdateServiceStateIfMatch(ctx, "svc-race", 101, 1001, ServiceStateExited, nowRFC3339())
	if err != nil || updated {
		t.Fatalf("stale identity update must be rejected (updated=false), got updated=%v err=%v", updated, err)
	}
	got, found, err := store.GetService(ctx, "svc-race")
	if err != nil || !found || got.PID != 202 || got.StartTicks != 2002 || got.State != ServiceStateRunning {
		t.Fatalf("newer service row was clobbered by stale update: got=%+v found=%v err=%v", got, found, err)
	}

	// Matching current identity (pid=202, startTicks=2002) updates cleanly.
	updated, err = store.UpdateServiceStateIfMatch(ctx, "svc-race", 202, 2002, ServiceStateExited, nowRFC3339())
	if err != nil || !updated {
		t.Fatalf("current identity update must succeed (updated=true), got updated=%v err=%v", updated, err)
	}
	got, found, err = store.GetService(ctx, "svc-race")
	if err != nil || !found || got.State != ServiceStateExited {
		t.Fatalf("expected state=exited after matching identity update, got=%+v found=%v err=%v", got, found, err)
	}
}
