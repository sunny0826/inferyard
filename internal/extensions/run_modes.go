package extensions

import (
	"context"
	"time"

	"inferyard/internal/platforms"
)

func executeLiveMode(
	ctx context.Context,
	session *liveSession,
	spec, cfg, bundle map[string]any,
	opts RunOptions,
	emit EmitFunc,
) ([]map[string]any, map[string]any, error) {
	switch asString(spec["definition"]) {
	case "closed_concurrency.v1":
		return runClosedMode(ctx, session, spec, cfg, opts, emit)
	case "native_tools.v1":
		rows, err := runToolsMode(ctx, session, spec, emit)
		return rows, nil, err
	default:
		rows, err := executeTotalV1(
			ctx, spec, session.adapter, session.store.Path(), cfg, bundle, session.guard, opts,
			func(arms []map[string]any) error {
				return emit("control_checkpoint", map[string]any{"arms": arms})
			},
		)
		return rows, nil, err
	}
}

func runClosedMode(
	ctx context.Context,
	session *liveSession,
	spec, cfg map[string]any,
	opts RunOptions,
	emit EmitFunc,
) ([]map[string]any, map[string]any, error) {
	clk := resolveClock(opts.ClockNS)
	var envOpt func(context.Context, map[string]any) (map[string]any, error)
	if opts.EnvironmentFn != nil {
		envOpt = func(c context.Context, _ map[string]any) (map[string]any, error) {
			return opts.EnvironmentFn(c)
		}
	}
	sampler := platforms.NewResourceSampler(platforms.LiveSamplerOptions{
		Sink:           session.store,
		Config:         cfg,
		ClockNS:        clk,
		DisableSensors: opts.DisableSensors,
		EnvironmentFn:  envOpt,
	})
	sampler.SetPhase("formal")
	if err := sampler.Start(context.Background()); err != nil {
		session.triggerStop()
		return nil, nil, err
	}
	session.resourceSampler = sampler

	capTracker, err := NewClientCapacity(clk, opts.BootIDFn, opts.ProcessStartTicksFn)
	if err != nil {
		return nil, nil, err
	}
	session.capacity = capTracker
	capTracker.Start()
	rows, runErr := RunClosed(ctx, spec, session.adapter, emit, session.stopCh, session.triggerStop, clk)
	capProof := capTracker.Close()
	session.capacity = nil
	if runErr != nil {
		return nil, nil, runErr
	}
	return rows, capProof, nil
}

func runToolsMode(
	ctx context.Context,
	session *liveSession,
	spec map[string]any,
	emit EmitFunc,
) ([]map[string]any, error) {
	cases, _ := strictMapSlice(spec["cases"])
	rows := make([]map[string]any, 0, len(cases))
	for _, caseDoc := range cases {
		if session.isStopped() || ctx.Err() != nil {
			row := map[string]any{
				"case_id":    caseDoc["case_id"],
				"state":      "not_executed",
				"error":      "guardian_stopped",
				"replies":    []any{},
				"executions": []map[string]any{},
			}
			checks, err := ScoreToolCase(caseDoc, row)
			if err != nil {
				return nil, err
			}
			row["checks"] = checks
			rows = append(rows, row)
			continue
		}
		chat := func(callCtx context.Context, messages []any, tools []map[string]any) (map[string]any, error) {
			return guardedCall(callCtx, session.stopCh, func(c context.Context) (map[string]any, error) {
				return session.adapter.Completion(c, messages, 0, tools, true)
			})
		}
		row, err := RunToolCase(ctx, spec, caseDoc, chat, emit)
		if err != nil {
			return nil, err
		}
		idle, idleErr := session.adapter.WaitIdle(ctx, 0, 5*time.Second)
		if idleErr != nil || !idle || asString(row["state"]) == "cancelled" {
			session.triggerStop()
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func allSlotsIdle(ctx context.Context, adapter *ExtensionTransport, concurrency int) bool {
	for i := 0; i < concurrency; i++ {
		idle, err := adapter.WaitIdle(ctx, i, 5*time.Second)
		if err != nil || !idle {
			return false
		}
	}
	return true
}

func cleanupLiveSession(session *liveSession) {
	if session.capacity != nil {
		_ = session.capacity.Close()
		session.capacity = nil
	}
	if session.resourceSampler != nil {
		_ = session.resourceSampler.Stop()
		session.resourceSampler = nil
	}
	if session.guard != nil && session.guard.Alive() {
		_ = session.guard.Close()
	}
	if session.adapter != nil {
		if !session.store.Sealed() {
			drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			session.unknown = !allSlotsIdle(drainCtx, session.adapter, session.adapter.Concurrency())
			cancel()
		}
		_ = session.adapter.Close()
	}
	if !session.store.Sealed() {
		_ = writeStopSnapshot(session.store, !session.unknown, nil)
		if !session.unknown {
			_ = session.lock.MarkClean()
		}
	}
	_ = session.store.Close()
}

func guardedCall[T any](ctx context.Context, stopCh <-chan struct{}, fn func(context.Context) (T, error)) (T, error) {
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stopCh:
			cancel()
		case <-done:
		}
	}()
	return fn(callCtx)
}
