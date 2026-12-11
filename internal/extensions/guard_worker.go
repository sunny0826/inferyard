package extensions

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/runtime"
)

var nonDarwinGuardEnvKeys = []string{"platform", "kernel", "cpu_model", "ac_online", "governor", "epp"}

type guardWorkerDeps struct {
	envFn      func(ctx context.Context) (map[string]any, error)
	diskFreeFn func(path string) (int64, error)
	extCPUFn   func() (float64, bool, error)
	sensors    runtime.SafetySensorSource
	clockNS    func() int64
}

// RunExtensionGuardWorker runs the independent safety/environment guard loop inside a dedicated
// child OS process (`inferyard _internal extension-guard`), reading one JSON init line from stdin,
// appending fsynced sample rows to the configured JSONL path, and emitting ready/unsafe events on stdout.
func RunExtensionGuardWorker(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runGuardWorker(ctx, args, stdin, stdout, stderr, guardWorkerDeps{})
}

func runGuardWorker(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
	deps guardWorkerDeps,
) int {
	if ctx == nil {
		ctx = context.Background()
	}
	fs := flag.NewFlagSet("_internal extension-guard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	outFlag := fs.String("out", "", "optional guardian JSONL output path")
	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "_internal extension-guard: %v\n", err)
		return exitBlocked
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "_internal extension-guard: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return exitBlocked
	}
	reader := bufio.NewReaderSize(stdin, 64*1024)
	initLine, err := reader.ReadBytes('\n')
	if err != nil && (!errors.Is(err, io.EOF) || len(initLine) == 0) {
		_, _ = fmt.Fprintf(stderr, "_internal extension-guard: read init: %v\n", err)
		return exitError
	}
	parsed, err := canonicaljson.ParseStrict(initLine)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "_internal extension-guard: parse init: %v\n", err)
		return exitBlocked
	}
	initDoc := asMap(parsed)
	if initDoc == nil {
		_, _ = fmt.Fprintln(stderr, "_internal extension-guard: init payload must be an object")
		return exitBlocked
	}
	outPath := asString(initDoc["path"])
	if *outFlag != "" {
		outPath = *outFlag
	}
	if outPath == "" {
		_, _ = fmt.Fprintln(stderr, "_internal extension-guard: missing output path")
		return exitBlocked
	}
	cfg := asMap(initDoc["config"])
	if cfg == nil {
		cfg = map[string]any{}
	}
	policy := asMap(initDoc["policy"])
	if policy == nil {
		policy = DefaultGuardPolicy()
	}
	if err := runGuardCaptureLoop(ctx, outPath, cfg, policy, reader, stdout, deps); err != nil {
		_, _ = fmt.Fprintf(stderr, "_internal extension-guard: %v\n", err)
		return exitError
	}
	return exitOK
}

func runGuardCaptureLoop(
	ctx context.Context,
	outPath string,
	cfg, policy map[string]any,
	stdinReader *bufio.Reader,
	stdout io.Writer,
	deps guardWorkerDeps,
) error {
	stream, err := openExclusiveNoFollow(outPath)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()

	clk := resolveClock(deps.clockNS)
	diskFreeFn := deps.diskFreeFn
	if diskFreeFn == nil {
		diskFreeFn = platforms.DiskFreeBytes
	}
	guard := runtime.NewSafetyGuard(cfg, nil, runtime.SafetyOptions{
		Policy:        policy,
		Budget:        map[string]any{},
		Sensors:       deps.sensors,
		EnvironmentFn: deps.envFn,
		ExternalCPUFn: deps.extCPUFn,
		ClockNS:       clk,
	})
	defer guard.Close()

	shutdownCh := watchGuardStdin(stdinReader)
	intervalSec, okInt := strictFiniteFloat(policy["interval_seconds"])
	if !okInt || intervalSec <= 0 {
		intervalSec = 0.5
	}
	interval := time.Duration(intervalSec * float64(time.Second))

	final := false
	emittedReady := false
	for {
		started := clk()
		safe, reason := executeGuardCheck(ctx, guard, cfg, diskFreeFn)
		last := guard.Last()
		env := asMap(last["environment"])
		row := map[string]any{
			"monotonic_ns":         started,
			"safe":                 safe,
			"reason":               reason,
			"environment_identity": buildGuardEnvIdentity(env),
			"observation":          last,
			"read_finished_ns":     clk(),
		}
		raw, mErr := canonicaljson.MarshalCompact(row)
		if mErr != nil {
			return mErr
		}
		if err := writeAllBytes(stream, raw); err != nil {
			return err
		}
		if err := stream.Sync(); err != nil {
			return err
		}
		if !safe {
			_ = emitGuardEvent(stdout, "unsafe", reason)
		}
		if !emittedReady {
			emittedReady = true
			if err := emitGuardEvent(stdout, "ready", nil); err != nil {
				return err
			}
		}
		if final {
			break
		}
		var shutdownNow bool
		shutdownNow, err = waitGuardInterval(ctx, shutdownCh, interval)
		if err != nil {
			return err
		}
		if shutdownNow {
			final = true
			elapsed := time.Duration(clk() - started)
			if rem := interval - elapsed; rem > 0 {
				if sErr := sleepWithContext(ctx, rem); sErr != nil {
					return sErr
				}
			}
		}
	}
	if err := stream.Sync(); err != nil {
		return err
	}
	return stream.Close()
}

func executeGuardCheck(
	ctx context.Context,
	guard *runtime.SafetyGuard,
	cfg map[string]any,
	diskFreeFn func(path string) (int64, error),
) (bool, any) {
	err := guard.Check(ctx, "periodic")
	if err == nil {
		if outCfg := asMap(cfg["output"]); outCfg != nil {
			env := asMap(guard.Last()["environment"])
			outRoot := asString(outCfg["root"])
			if outRoot != "" {
				anc := platforms.ExistingAncestor(outRoot)
				free, dErr := diskFreeFn(anc)
				if dErr != nil {
					err = dErr
				} else {
					err = runtime.CheckResources(cfg, env["mem_available_bytes"], free)
				}
			}
		}
	}
	if err == nil {
		return true, nil
	}
	var pe *evidence.PreflightError
	if errors.As(err, &pe) {
		return false, pe.Error()
	}
	return false, "independent_guard_source_unavailable"
}

func buildGuardEnvIdentity(env map[string]any) map[string]any {
	var keys []string
	if env != nil && asString(env["platform"]) == "Darwin" {
		keys = analysis.EnvironmentFields([]map[string]any{env}, false)
	} else {
		keys = nonDarwinGuardEnvKeys
	}
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if env != nil {
			out[k] = env[k]
		} else {
			out[k] = nil
		}
	}
	return out
}

func watchGuardStdin(reader *bufio.Reader) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > 0 {
				if parsed, pErr := canonicaljson.ParseStrict(line); pErr == nil {
					if m := asMap(parsed); m != nil && asString(m["event"]) == "shutdown" {
						return
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return ch
}

func waitGuardInterval(ctx context.Context, shutdownCh <-chan struct{}, interval time.Duration) (bool, error) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-shutdownCh:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timer.C:
		return false, nil
	}
}

func emitGuardEvent(w io.Writer, event string, reason any) error {
	payload := map[string]any{"event": event}
	if reason != nil {
		payload["reason"] = reason
	}
	raw, err := canonicaljson.MarshalCompact(payload)
	if err != nil {
		return err
	}
	return writeAllBytes(w, raw)
}
