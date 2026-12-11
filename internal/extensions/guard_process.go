package extensions

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

const (
	defaultGuardStartTimeout     = 5 * time.Second
	defaultGuardGracefulTimeout  = 5 * time.Second
	defaultGuardTerminateTimeout = 5 * time.Second
	defaultGuardKillTimeout      = 2 * time.Second
)

// GuardOptions configures IndependentGuard process launching and test hooks.
type GuardOptions struct {
	CommandFactory    GuardCommandFactory
	ProcessStartTicks func(pid int) (int64, error)
	BootIDFn          func() (string, error)
	StartTimeout      time.Duration
	GracefulTimeout   time.Duration
	TerminateTimeout  time.Duration
	KillTimeout       time.Duration
}

// IndependentGuard supervises a separate OS process executing RunExtensionGuardWorker,
// matching cli/src/inferyard/extensions/workflow.py:IndependentGuard.
type IndependentGuard struct {
	path             string
	config           map[string]any
	policy           map[string]any
	clockID          string
	commandFactory   GuardCommandFactory
	startTicksFn     func(pid int) (int64, error)
	startTimeout     time.Duration
	gracefulTimeout  time.Duration
	terminateTimeout time.Duration
	killTimeout      time.Duration

	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	pid        int
	startTicks int64
	exitCode   int
	hasExited  bool
	closed     bool

	alive  atomic.Bool
	unsafe atomic.Bool

	readyOnce sync.Once
	readyCh   chan struct{}
	stopOnce  sync.Once
	stopCh    chan struct{}
	doneCh    chan struct{}
}

// NewIndependentGuard creates a new unstarted IndependentGuard writing samples to path.
func NewIndependentGuard(path string, cfg, policy map[string]any, opts GuardOptions) (*IndependentGuard, error) {
	clockID, err := resolveClockID(opts.BootIDFn)
	if err != nil {
		return nil, err
	}
	ticksFn := opts.ProcessStartTicks
	if ticksFn == nil {
		ticksFn = platforms.ProcessStartTicks
	}
	startT := opts.StartTimeout
	if startT <= 0 {
		startT = defaultGuardStartTimeout
	}
	graceT := opts.GracefulTimeout
	if graceT <= 0 {
		graceT = defaultGuardGracefulTimeout
	}
	termT := opts.TerminateTimeout
	if termT <= 0 {
		termT = defaultGuardTerminateTimeout
	}
	killT := opts.KillTimeout
	if killT <= 0 {
		killT = defaultGuardKillTimeout
	}
	return &IndependentGuard{
		path:             path,
		config:           deepCopyMap(cfg),
		policy:           resolveGuardPolicy(policy),
		clockID:          clockID,
		commandFactory:   opts.CommandFactory,
		startTicksFn:     ticksFn,
		startTimeout:     startT,
		gracefulTimeout:  graceT,
		terminateTimeout: termT,
		killTimeout:      killT,
		exitCode:         -1,
		readyCh:          make(chan struct{}),
		stopCh:           make(chan struct{}),
		doneCh:           make(chan struct{}),
	}, nil
}

func defaultGuardCommand(ctx context.Context, outputPath string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, exe, "_internal", "extension-guard", "--out", outputPath), nil
}

// Start spawns the independent guard subprocess, sends its initialization payload,
// waits for the first sample readiness signal, and binds its OS process_start_ticks.
func (g *IndependentGuard) Start(ctx context.Context) error {
	factory := g.commandFactory
	if factory == nil {
		factory = defaultGuardCommand
	}
	// Do not bind the child lifetime to the caller ctx directly so Close() controls graceful final-sample shutdown.
	cmd, err := factory(context.Background(), g.path)
	if err != nil {
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}

	g.mu.Lock()
	g.cmd = cmd
	g.stdin = stdin
	g.pid = cmd.Process.Pid
	g.mu.Unlock()
	g.alive.Store(true)

	go g.readStdout(stdout)
	go g.waitChild(cmd)

	initBytes, err := canonicaljson.MarshalCompact(map[string]any{
		"path":   g.path,
		"config": g.config,
		"policy": g.policy,
	})
	if err != nil || writeAllBytes(stdin, initBytes) != nil {
		_ = g.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}

	timer := time.NewTimer(g.startTimeout)
	defer timer.Stop()
	select {
	case <-g.readyCh:
	case <-g.doneCh:
		_ = g.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	case <-timer.C:
		_ = g.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	case <-ctx.Done():
		_ = g.Close()
		return ctx.Err()
	}

	if !g.alive.Load() {
		_ = g.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}
	ticks, err := g.startTicksFn(g.pid)
	if err != nil || ticks <= 0 {
		_ = g.Close()
		return evidence.NewEvidenceError("independent_guard_did_not_start")
	}
	g.mu.Lock()
	g.startTicks = ticks
	g.mu.Unlock()
	return nil
}

func (g *IndependentGuard) readStdout(r io.Reader) {
	reader := bufio.NewReaderSize(r, 16*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if parsed, pErr := canonicaljson.ParseStrict(line); pErr == nil {
				if m := asMap(parsed); m != nil {
					switch asString(m["event"]) {
					case "ready":
						g.readyOnce.Do(func() { close(g.readyCh) })
					case "unsafe":
						g.unsafe.Store(true)
						g.signalStop()
					}
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (g *IndependentGuard) waitChild(cmd *exec.Cmd) {
	err := cmd.Wait()
	code := 0
	if err != nil {
		code = -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
	}
	g.mu.Lock()
	g.exitCode = code
	g.hasExited = true
	g.mu.Unlock()
	g.alive.Store(false)
	g.signalStop()
	close(g.doneCh)
}

func (g *IndependentGuard) signalStop() {
	g.stopOnce.Do(func() { close(g.stopCh) })
}

// Stopped reports whether the guard flagged an unsafe condition or exited.
func (g *IndependentGuard) Stopped() bool {
	if g == nil {
		return true
	}
	return g.unsafe.Load() || !g.alive.Load()
}

// Unsafe reports whether the guard observed any unsafe check result.
func (g *IndependentGuard) Unsafe() bool { return g != nil && g.unsafe.Load() }

// Alive reports whether the guard subprocess is currently running.
func (g *IndependentGuard) Alive() bool { return g != nil && g.alive.Load() }

// StopCh closes as soon as the guard reports unsafe or exits.
func (g *IndependentGuard) StopCh() <-chan struct{} { return g.stopCh }

// ClockID returns `<boot_id>:CLOCK_MONOTONIC` bound to this guard.
func (g *IndependentGuard) ClockID() string { return g.clockID }

// Policy returns a defensive copy of the guard policy.
func (g *IndependentGuard) Policy() map[string]any { return deepCopyMap(g.policy) }

// PID returns the child guard process ID.
func (g *IndependentGuard) PID() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pid
}

// ExitCode returns the guard process exit code (-1 until exited).
func (g *IndependentGuard) ExitCode() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exitCode
}

// Close requests graceful shutdown (final sample capture), escalating to SIGTERM then SIGKILL.
func (g *IndependentGuard) Close() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	cmd := g.cmd
	stdin := g.stdin
	g.stdin = nil
	g.mu.Unlock()

	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if stdin != nil {
		_ = emitGuardEvent(stdin, "shutdown", nil)
		_ = stdin.Close()
	}
	if waitDone(g.doneCh, g.gracefulTimeout) {
		return nil
	}
	_ = gracefulTerminate(cmd.Process)
	if !waitDone(g.doneCh, g.terminateTimeout) {
		_ = cmd.Process.Kill()
		_ = waitDone(g.doneCh, g.killTimeout)
	}
	return evidence.NewEvidenceError("independent_guard_did_not_stop_cleanly")
}

// Evidence reads the sealed guardian.jsonl samples and returns the packet guard payload.
func (g *IndependentGuard) Evidence() (map[string]any, error) {
	rows, truncated, err := evidence.ReadJSONL(g.path, true)
	if err != nil || truncated || g.ExitCode() != 0 {
		return nil, evidence.NewEvidenceError("independent_guard_evidence_incomplete")
	}
	polSHA, err := canonicalDigest(g.policy)
	if err != nil {
		return nil, evidence.NewEvidenceError("independent_guard_evidence_incomplete")
	}
	g.mu.Lock()
	pid := g.pid
	ticks := g.startTicks
	g.mu.Unlock()
	return map[string]any{
		"pid":                 int64(pid),
		"process_start_ticks": ticks,
		"clock_id":            g.clockID,
		"policy_sha256":       polSHA,
		"policy":              deepCopyMap(g.policy),
		"samples":             rows,
	}, nil
}

func waitDone(ch <-chan struct{}, timeout time.Duration) bool {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	}
}
