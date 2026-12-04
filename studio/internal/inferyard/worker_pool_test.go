package inferyard

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkerPoolHelperProcess(t *testing.T) {
	mode := os.Getenv("GO_INFERYARD_WORKER_HELPER")
	if mode == "" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if countFile := os.Getenv("HELPER_SPAWN_FILE"); countFile != "" {
		f, err := os.OpenFile(countFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%s\n", strings.Join(args, " "))
			_ = f.Close()
		}
	}

	if mode == "unsupported" {
		if len(args) > 0 && args[0] == "worker" {
			fmt.Fprintln(os.Stderr, "unrecognized subcommand: worker")
			os.Exit(2)
		}
		if os.Getenv(StderrEventsEnv) == "1" {
			fmt.Fprintf(os.Stderr, "%s{\"kind\":\"run_created\",\"run_id\":\"r-fb\",\"run_path\":\"/tmp/r-fb\"}\n", StderrEventPrefix)
			fmt.Fprintf(os.Stderr, "%s{\"kind\":\"batch_trial_sealed\",\"trial_id\":\"t1\",\"completed\":2}\n", StderrEventPrefix)
		}
		fmt.Fprintln(os.Stderr, "visible stderr line")
		fmt.Fprintf(os.Stdout, `{"status":"ok","args":%q}`, strings.Join(args, ","))
		os.Exit(0)
	}

	if len(args) < 2 || args[0] != "worker" || args[1] != "--stdio" {
		os.Exit(2)
	}
	enc := json.NewEncoder(os.Stdout)
	_ = enc.Encode(map[string]any{"inferyard_worker": 1, "pid": os.Getpid()})

	type inFrame struct {
		ID           uint64            `json:"id"`
		Op           string            `json:"op"`
		Argv         []string          `json:"argv"`
		Cwd          string            `json:"cwd"`
		Env          map[string]string `json:"env"`
		StreamEvents bool              `json:"stream_events"`
	}
	inCh := make(chan inFrame, 16)
	go func() {
		defer close(inCh)
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			var f inFrame
			if json.Unmarshal(sc.Bytes(), &f) == nil {
				inCh <- f
			}
		}
	}()

	for req := range inCh {
		if req.Op != "exec" {
			continue
		}
		cmdName := ""
		if len(req.Argv) > 0 {
			cmdName = req.Argv[0]
		}
		switch cmdName {
		case "sleep-cancel":
			if startedFile := req.Env["HELPER_STARTED_FILE"]; startedFile != "" {
				_ = os.WriteFile(startedFile, []byte("1"), 0o600)
			}
			cancelled := false
			for sub := range inCh {
				if sub.ID == req.ID && sub.Op == "cancel" {
					cancelled = true
					break
				}
			}
			if !cancelled {
				os.Exit(0)
			}
			if mode == "hang-cancel" {
				time.Sleep(10 * time.Second)
			}
			_ = enc.Encode(map[string]any{
				"id":        req.ID,
				"type":      "done",
				"exit_code": ExitCancelled,
				"stdout":    "",
				"stderr":    "interrupted\n",
			})
		default:
			_ = enc.Encode(map[string]any{"id": req.ID, "type": "stderr", "line": "progress line 1"})
			_ = enc.Encode(map[string]any{"id": req.ID, "type": "stderr", "line": StderrEventPrefix + `{"kind":"run_created","run_id":"ctrl-strip"}`})
			if req.StreamEvents {
				_ = enc.Encode(map[string]any{
					"id":    req.ID,
					"type":  "event",
					"event": map[string]any{"kind": LiveEventRunCreated, "run_id": "r-1", "run_path": "/tmp/r-1"},
				})
				_ = enc.Encode(map[string]any{
					"id":    req.ID,
					"type":  "event",
					"event": map[string]any{"kind": LiveEventTrialEvent, "run_id": "r-1", "row": map[string]any{"seq": 1, "event_type": "request_started"}},
				})
				_ = enc.Encode(map[string]any{
					"id":    req.ID,
					"type":  "event",
					"event": map[string]any{"kind": LiveEventMemorySample, "run_id": "r-1", "row": map[string]any{"seq": 1, "phase": "formal"}},
				})
				_ = enc.Encode(map[string]any{
					"id":    req.ID,
					"type":  "event",
					"event": map[string]any{"kind": LiveEventBatchTrialSealed, "trial_id": "t-1", "completed": 3},
				})
			}
			stdoutObj, _ := json.Marshal(map[string]any{
				"worker_pid": os.Getpid(),
				"argv":       req.Argv,
				"custom_env": req.Env["CUSTOM_TEST_VAR"],
			})
			_ = enc.Encode(map[string]any{
				"id":        req.ID,
				"type":      "done",
				"exit_code": 0,
				"stdout":    string(stdoutObj),
				"stderr":    "progress line 1\n" + StderrEventPrefix + "{\"kind\":\"run_created\",\"run_id\":\"leak\"}\n",
			})
		}
	}
	os.Exit(0)
}

func writeHelperCLIWrapper(t *testing.T, mode, spawnLog string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper helper requires unix")
	}
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "inferyard-helper")
	script := fmt.Sprintf(
		"#!/bin/sh\nexport GO_INFERYARD_WORKER_HELPER=%s\nexport HELPER_SPAWN_FILE=%s\nexec %s -test.run=^TestWorkerPoolHelperProcess$ -- \"$@\"\n",
		strconv.Quote(mode),
		strconv.Quote(spawnLog),
		strconv.Quote(testBin),
	)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func countLinesInFile(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return 0
	}
	return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
}

func TestWorkerPoolHandshakeReuseAndLiveEvents(t *testing.T) {
	spawnLog := filepath.Join(t.TempDir(), "spawns.log")
	cli := writeHelperCLIWrapper(t, "warm", spawnLog)
	pool := NewWorkerPool()
	defer pool.Close()

	t.Setenv("CUSTOM_TEST_VAR", "hello-warm")

	var mu sync.Mutex
	var events []LiveEvent
	var stderrLines []string
	ctx := WithEventHandler(context.Background(), func(ev LiveEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})

	out1, err := pool.ExecStream(ctx, func(line string) {
		mu.Lock()
		stderrLines = append(stderrLines, line)
		mu.Unlock()
	}, cli, "run", "--config", "/tmp/c.toml")
	if err != nil || out1.ExitCode != 0 {
		t.Fatalf("first ExecStream failed: err=%v out=%+v", err, out1)
	}

	var resp1 struct {
		WorkerPID int      `json:"worker_pid"`
		CustomEnv string   `json:"custom_env"`
		Argv      []string `json:"argv"`
	}
	if err := json.Unmarshal(out1.Stdout, &resp1); err != nil || resp1.WorkerPID <= 0 || resp1.CustomEnv != "hello-warm" {
		t.Fatalf("unexpected stdout1: %s err=%v", string(out1.Stdout), err)
	}
	if strings.Contains(string(out1.Stderr), StderrEventPrefix) || strings.TrimSpace(string(out1.Stderr)) != "progress line 1" {
		t.Fatalf("control line leaked into out1.Stderr: %q", string(out1.Stderr))
	}

	// Second call must reuse the exact same warm worker PID without spawning another process.
	t.Setenv("CUSTOM_TEST_VAR", "second-call")
	out2, err := pool.Exec(context.Background(), cli, "--version")
	if err != nil || out2.ExitCode != 0 {
		t.Fatalf("second Exec failed: err=%v out=%+v", err, out2)
	}
	var resp2 struct {
		WorkerPID int    `json:"worker_pid"`
		CustomEnv string `json:"custom_env"`
	}
	if err := json.Unmarshal(out2.Stdout, &resp2); err != nil {
		t.Fatal(err)
	}
	if resp2.WorkerPID != resp1.WorkerPID || resp2.CustomEnv != "second-call" {
		t.Fatalf("expected warm worker reuse pid=%d, got pid=%d env=%q", resp1.WorkerPID, resp2.WorkerPID, resp2.CustomEnv)
	}
	if spawns := countLinesInFile(spawnLog); spawns != 1 {
		t.Fatalf("expected 1 worker spawn across 2 calls, got %d", spawns)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(stderrLines) != 1 || stderrLines[0] != "progress line 1" {
		t.Fatalf("unexpected stderrLines: %+v", stderrLines)
	}
	// 1 control line from stderr frame + 4 structured event frames = 5 events
	if len(events) != 5 || events[1].Kind != LiveEventRunCreated || events[2].Kind != LiveEventTrialEvent ||
		events[3].Kind != LiveEventMemorySample || events[4].Kind != LiveEventBatchTrialSealed || events[4].Completed != 3 {
		t.Fatalf("unexpected live events: %+v", events)
	}
}

func TestWorkerPoolFallbackOnUnsupportedScriptAndStripControlStderr(t *testing.T) {
	spawnLog := filepath.Join(t.TempDir(), "spawns.log")
	cli := writeHelperCLIWrapper(t, "unsupported", spawnLog)
	pool := NewWorkerPool()
	defer pool.Close()

	var events []LiveEvent
	var stderrLines []string
	ctx := WithEventHandler(context.Background(), func(ev LiveEvent) {
		events = append(events, ev)
	})
	out1, err := pool.ExecStream(ctx, func(line string) {
		stderrLines = append(stderrLines, line)
	}, cli, "run", "--config", "x.toml")
	if err != nil || out1.ExitCode != 0 {
		t.Fatalf("fallback ExecStream failed: err=%v out=%+v", err, out1)
	}
	if strings.Contains(string(out1.Stderr), StderrEventPrefix) || strings.TrimSpace(string(out1.Stderr)) != "visible stderr line" {
		t.Fatalf("control lines were not stripped from fallback stderr: %q", string(out1.Stderr))
	}
	if len(stderrLines) != 1 || stderrLines[0] != "visible stderr line" {
		t.Fatalf("unexpected fallback stderr callback lines: %+v", stderrLines)
	}
	if len(events) != 2 || events[0].Kind != LiveEventRunCreated || events[1].Kind != LiveEventBatchTrialSealed || events[1].Completed != 2 {
		t.Fatalf("expected 2 parsed stderr live events, got %+v", events)
	}

	// Second call must skip `worker --stdio` probe (only 1 additional spawn instead of 2).
	before := countLinesInFile(spawnLog)
	out2, err := pool.Exec(context.Background(), cli, "status")
	if err != nil || out2.ExitCode != 0 {
		t.Fatalf("second fallback Exec failed: err=%v out=%+v", err, out2)
	}
	after := countLinesInFile(spawnLog)
	if after-before != 1 {
		t.Fatalf("expected unsupported binary to skip worker --stdio on subsequent call, delta=%d", after-before)
	}
}

func TestWorkerPoolCancelIsolationAndHungKill(t *testing.T) {
	t.Run("graceful cancel keeps worker reusable", func(t *testing.T) {
		spawnLog := filepath.Join(t.TempDir(), "spawns.log")
		cli := writeHelperCLIWrapper(t, "warm", spawnLog)
		pool := NewWorkerPool()
		defer pool.Close()

		startedFile := filepath.Join(t.TempDir(), "started")
		t.Setenv("HELPER_STARTED_FILE", startedFile)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan Execution, 1)
		go func() {
			out, _ := pool.Exec(ctx, cli, "sleep-cancel")
			done <- out
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(startedFile); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		out := <-done
		if out.Status != Cancelled || out.ExitCode != ExitCancelled {
			t.Fatalf("expected graceful cancelled exit 130, got %+v", out)
		}

		// Subsequent command reuses the same healthy worker (total spawns == 1).
		out2, err := pool.Exec(context.Background(), cli, "ping")
		if err != nil || out2.ExitCode != 0 {
			t.Fatalf("post-cancel Exec failed: err=%v out=%+v", err, out2)
		}
		if spawns := countLinesInFile(spawnLog); spawns != 1 {
			t.Fatalf("expected healthy cancelled worker to be reused (1 spawn), got %d", spawns)
		}
	})

	t.Run("hung worker on cancel is killed after drain grace", func(t *testing.T) {
		spawnLog := filepath.Join(t.TempDir(), "spawns.log")
		cli := writeHelperCLIWrapper(t, "hang-cancel", spawnLog)
		pool := NewWorkerPool()
		pool.GracePeriod = 50 * time.Millisecond
		defer pool.Close()

		startedFile := filepath.Join(t.TempDir(), "started-hang")
		t.Setenv("HELPER_STARTED_FILE", startedFile)

		ctx, cancel := context.WithCancel(WithDrainGrace(context.Background(), 60*time.Millisecond))
		done := make(chan Execution, 1)
		go func() {
			out, _ := pool.Exec(ctx, cli, "sleep-cancel")
			done <- out
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(startedFile); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancelAt := time.Now()
		cancel()
		out := <-done
		if time.Since(cancelAt) > 2*time.Second || out.Status != Cancelled {
			t.Fatalf("hung worker was not killed promptly: elapsed=%v out=%+v", time.Since(cancelAt), out)
		}

		// Next call spawns a fresh worker (total spawns == 2).
		out2, err := pool.Exec(context.Background(), cli, "ping")
		if err != nil || out2.ExitCode != 0 {
			t.Fatalf("recovery Exec failed: err=%v out=%+v", err, out2)
		}
		if spawns := countLinesInFile(spawnLog); spawns != 2 {
			t.Fatalf("expected hung worker discarded and fresh worker spawned (2 spawns), got %d", spawns)
		}
	})

	t.Run("idle worker unexpected exit does not block checkout or close", func(t *testing.T) {
		spawnLog := filepath.Join(t.TempDir(), "spawns-exit.log")
		cli := writeHelperCLIWrapper(t, "exit-idle", spawnLog)
		pool := NewWorkerPool()
		defer pool.Close()

		if out, err := pool.Exec(context.Background(), cli, "ping"); err != nil || out.ExitCode != 0 {
			t.Fatalf("initial Exec failed: err=%v out=%+v", err, out)
		}
		pool.mu.Lock()
		var idle *warmWorker
		for _, w := range pool.idle {
			if w != nil {
				idle = w
			}
		}
		pool.mu.Unlock()
		if idle == nil || idle.cmd.Process == nil {
			t.Fatal("expected cached idle worker")
		}
		_ = idle.cmd.Process.Kill()
		<-idle.doneCh

		// Checkout discards dead worker without closeGracefully hanging, and spawns fresh worker.
		out2, err := pool.Exec(context.Background(), cli, "ping")
		if err != nil || out2.ExitCode != 0 {
			t.Fatalf("Exec after idle worker death failed: err=%v out=%+v", err, out2)
		}
		if spawns := countLinesInFile(spawnLog); spawns != 2 {
			t.Fatalf("expected dead idle worker replaced (2 spawns), got %d", spawns)
		}
	})
}
