package extensions

import (
	"context"
	"path/filepath"
	goruntime "runtime"
	"sync"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/internal/runtime"
)

// RunExtension executes a frozen extension plan against a live loopback service and writes
// a sealed extension_packet.v2 directory, matching `inferyard extension run --plan <path> --config <path> --out <dir>`.
func RunExtension(ctx context.Context, opts RunOptions) Result {
	const cmd = "extension run"
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return mapErrorToResult(cmd, err)
	}
	packetDir, summary, err := runExtensionInternal(ctx, opts)
	if err != nil {
		return mapErrorToResult(cmd, err)
	}
	return okResult(cmd, "executed", packetDir, summary)
}

func runExtensionInternal(ctx context.Context, opts RunOptions) (string, map[string]any, error) {
	if goruntime.GOOS == "windows" && !opts.AllowWindowsLive {
		return "", nil, &evidence.PreflightError{Code: "windows_phase2_live_not_supported"}
	}
	resolvedCfg, err := evidence.ResolvePath(opts.ConfigPath)
	if err != nil {
		return "", nil, err
	}
	loaded, err := config.LoadConfigWithBundle(resolvedCfg)
	if err != nil {
		return "", nil, err
	}
	plan, err := readFrozenPlan(opts.PlanPath, loaded)
	if err != nil {
		return "", nil, err
	}
	sourceID := resolveSourceIdentity(opts.SourceIdentity, opts.ToolVersion)
	spec := asMap(plan["spec"])
	if asString(spec["definition"]) == "total_observer_control.v2" {
		return liveComplete(ctx, plan, loaded, opts.OutDir, sourceID, opts)
	}
	return runLiveStandard(ctx, plan, loaded, sourceID, opts)
}

type liveSession struct {
	store           *ExtensionJournal
	lock            *hostlock.Lock
	stopCh          chan struct{}
	stopOnce        sync.Once
	adapter         *ExtensionTransport
	guard           *IndependentGuard
	resourceSampler platforms.LiveSampler
	capacity        *ClientCapacity
	unknown         bool
}

func (s *liveSession) triggerStop() {
	s.stopOnce.Do(func() { close(s.stopCh) })
}

func (s *liveSession) isStopped() bool {
	select {
	case <-s.stopCh:
		return true
	default:
		return false
	}
}

func runLiveStandard(
	ctx context.Context,
	plan map[string]any,
	loaded *config.LoadedConfig,
	sourceID string,
	opts RunOptions,
) (string, map[string]any, error) {
	cfg := deepCopyMap(loaded.Config)
	bundle := deepCopyMap(loaded.Bundle)
	spec := asMap(plan["spec"])
	secret, red, err := prepareLiveRedactor(cfg, []any{plan, cfg, bundle}, true)
	if err != nil {
		return "", nil, err
	}
	lock, err := acquireHostLock(opts.LockPath, opts.StatePath)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = lock.Release() }()
	if lock.State().Dirty {
		return "", nil, evidence.NewEvidenceError("extension_host_dirty_requires_existing_recovery_flow")
	}

	preflightFn := opts.PreflightFn
	if preflightFn == nil {
		preflightFn = runtime.StaticPreflight
	}
	preRes, err := preflightFn(ctx, cfg, runtime.PreflightOptions{
		Bundle:            bundle,
		ProcessStartTicks: opts.ProcessStartTicksFn,
	})
	if err != nil {
		return "", nil, err
	}
	clk := resolveClock(opts.ClockNS)
	store, err := OpenExtensionJournal(opts.OutDir, red, clk)
	if err != nil {
		return "", nil, err
	}
	session := &liveSession{
		store:   store,
		lock:    lock,
		stopCh:  make(chan struct{}),
		unknown: true,
	}
	emit := func(kind string, data map[string]any) error {
		_, eErr := store.Event(kind, "formal", data["request_id"], data, nil)
		return eErr
	}

	var watchCancel context.CancelFunc
	defer func() {
		if watchCancel != nil {
			watchCancel()
		}
		cleanupLiveSession(session)
	}()

	if err := writeLiveSnapshots(store, sourceID, plan, cfg, bundle, preRes.Identity); err != nil {
		return "", nil, err
	}
	concurrency := 1
	if s64, ok := strictInt64(spec["server_slots"]); ok && s64 > 0 {
		concurrency = int(s64)
	}
	bundleCases, _ := strictMapSlice(bundle["cases"])
	adapter, err := NewExtensionTransport(cfg, bundleCases, TransportOptions{
		AnswerPolicy: asMap(bundle["answer_policy"]),
		Secret:       secret,
		Concurrency:  concurrency,
		Emit:         emit,
		Transport:    opts.HTTPTransport,
	})
	if err != nil {
		return "", nil, err
	}
	session.adapter = adapter
	defn := asString(spec["definition"])
	if _, err := adapter.Verify(ctx, defn == "native_tools.v1"); err != nil {
		return "", nil, err
	}

	guard, err := NewIndependentGuard(filepath.Join(store.Path(), "guardian.jsonl"), cfg, opts.GuardPolicy, GuardOptions{
		CommandFactory:    opts.GuardCommandFactory,
		ProcessStartTicks: opts.ProcessStartTicksFn,
		BootIDFn:          opts.BootIDFn,
	})
	if err != nil {
		return "", nil, err
	}
	session.guard = guard
	if err := guard.Start(ctx); err != nil {
		return "", nil, err
	}
	watchCtx, cancelWatch := context.WithCancel(context.Background())
	watchCancel = cancelWatch
	go func() {
		select {
		case <-guard.StopCh():
			session.triggerStop()
		case <-watchCtx.Done():
		}
	}()
	if guard.Stopped() {
		return "", nil, evidence.NewEvidenceError("extension_independent_guard_stopped")
	}

	ep := asMap(cfg["endpoint"])
	epPID, _ := strictInt64(ep["server_pid"])
	epTicks, _ := strictInt64(ep["process_start_ticks"])
	if _, err := lock.MarkDirty(store.RunID(), asString(ep["url"]), epPID, epTicks, "extension", "extension"); err != nil {
		return "", nil, err
	}
	if _, err := guardedCall(ctx, session.stopCh, func(c context.Context) (struct{}, error) {
		return struct{}{}, adapter.ProbeCancellation(c)
	}); err != nil {
		return "", nil, err
	}

	rows, capacityProof, err := executeLiveMode(ctx, session, spec, cfg, bundle, opts, emit)
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, err
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}

	session.unknown = !allSlotsIdle(ctx, adapter, concurrency)
	cancelWatch()
	if err := guard.Close(); err != nil {
		return "", nil, err
	}
	if guard.Unsafe() || guard.ExitCode() != 0 {
		session.triggerStop()
	}
	if session.resourceSampler != nil {
		if err := session.resourceSampler.Stop(); err != nil {
			session.triggerStop()
		}
		session.resourceSampler = nil
	}

	packet := map[string]any{
		"spec":          spec,
		"rows":          rows,
		"evidence_kind": "live",
	}
	if capacityProof != nil {
		packet["client_capacity"] = capacityProof
	}
	if defn == "total_observer_control.v1" {
		ev, gErr := guard.Evidence()
		if gErr != nil {
			return "", nil, gErr
		}
		packet["guard"] = ev
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if session.isStopped() || session.unknown {
		return "", nil, evidence.NewEvidenceError("extension_safety_stop_or_drain_incomplete")
	}
	return finalizeLivePacket(store, lock, packet)
}
