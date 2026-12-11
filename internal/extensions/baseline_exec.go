package extensions

import (
	"context"
	"fmt"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/redaction"
	"inferyard/internal/runtime"
	"inferyard/internal/scoring"
)

type prepareRequestAdapter interface {
	PrepareRequest(body map[string]any) (map[string]any, error)
}

type seedBindingAdapter interface {
	SeedVerifiedBinding(cfg, serviceBinding map[string]any)
}

type verifyServiceAdapter interface {
	VerifyService(ctx context.Context, timeout time.Duration) error
}

// runBaselineOffArm runs the exact formal trial workload in memory with NO disk writes,
// NO ResourceSampler, and NO in-process SafetyGuard (common IndependentGuard covers all arms).
func runBaselineOffArm(
	ctx context.Context,
	plan map[string]any,
	caseOrder []string,
	cfg, bundle map[string]any,
	secret string,
	red *redaction.Redactor,
	lock *hostlock.Lock,
	guard *IndependentGuard,
	scoringCtx *scoring.Context,
	opts RunOptions,
) (*BaselineJournal, error) {
	clk := resolveClock(opts.ClockNS)
	baseline, err := NewBaselineJournal(plan, cfg, bundle, guard.ClockID(), red)
	if err != nil {
		return nil, err
	}
	preflightFn := opts.PreflightFn
	if preflightFn == nil {
		preflightFn = runtime.StaticPreflight
	}
	envFn := opts.EnvironmentFn
	if envFn == nil {
		envFn = func(c context.Context) (map[string]any, error) { return map[string]any{}, nil }
	}
	preRes, err := preflightFn(ctx, cfg, runtime.PreflightOptions{
		Bundle:            bundle,
		ProcessStartTicks: opts.ProcessStartTicksFn,
		EnvironmentFn: func(eCtx context.Context, _ map[string]any) (map[string]any, error) {
			return envFn(eCtx)
		},
	})
	if err != nil {
		return nil, err
	}
	baseline.Snapshot("environment.start.json", asMap(preRes.Identity["environment"]))
	if evidence.IsLocalConfig(cfg) {
		if err := runtime.AdmitLocalHostWithBundle(lock, cfg, bundle, preRes); err != nil {
			return nil, err
		}
	}

	origin := preRes.Origin
	if origin == "" {
		origin = asString(asMap(cfg["endpoint"])["url"])
	}
	adapterFactory := opts.AdapterFactory
	if adapterFactory == nil {
		adapterFactory = adapters.BuildAdapter
	}
	adapter, err := adapterFactory(cfg, adapters.Options{
		Origin:     origin,
		Secret:     secret,
		Clock:      clk,
		StartTicks: opts.ProcessStartTicksFn,
		Transport:  opts.HTTPTransport,
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = adapter.Close() }()
	adapter.SetCaptureArrivals(true)
	if seeder, ok := adapter.(seedBindingAdapter); ok && evidence.IsLocalConfig(cfg) {
		seeder.SeedVerifiedBinding(cfg, asMap(preRes.Identity["process"]))
	}

	if err := prepareBaselineService(ctx, adapter, cfg, baseline, lock); err != nil {
		return nil, err
	}
	budgets, err := runtime.CollectBudgets(ctx, adapter, cfg, bundle, caseOrder, "run")
	if err != nil {
		return nil, err
	}
	baseline.Snapshot("token-budgets.json", budgets)

	casesByID := map[string]map[string]any{}
	var toPrepare []map[string]any
	if bCases, ok := strictMapSlice(bundle["cases"]); ok {
		for _, c := range bCases {
			casesByID[asString(c["case_id"])] = c
			toPrepare = append(toPrepare, c)
		}
	}
	if err := scoringCtx.Prepare(toPrepare); err != nil {
		return nil, err
	}

	execCfg := asMap(cfg["execution"])
	warmupCount, _ := strictInt64(execCfg["warmup_count"])
	warmupPrompt := asString(execCfg["warmup_prompt"])
	ordinal := 0
	for i := int64(0); i < warmupCount; i++ {
		if guard.Stopped() {
			return nil, evidence.NewEvidenceError("total_control_common_guard_stopped")
		}
		ordinal++
		term, err := runBaselineRequest(ctx, adapter, cfg, bundle, baseline, lock, scoringCtx, red, clk, "warmup", warmupPrompt, nil, nil, ordinal)
		if err != nil {
			return nil, err
		}
		if asString(term["execution_state"]) != "completed" {
			return nil, &evidence.PreflightError{Code: "warmup_failed"}
		}
	}
	for i, cid := range caseOrder {
		if guard.Stopped() {
			return nil, evidence.NewEvidenceError("total_control_common_guard_stopped")
		}
		ordinal++
		idx := i
		caseDoc := casesByID[cid]
		if _, err := runBaselineRequest(ctx, adapter, cfg, bundle, baseline, lock, scoringCtx, red, clk, "formal", asString(caseDoc["prompt"]), caseDoc, &idx, ordinal); err != nil {
			return nil, err
		}
	}
	if vs, ok := adapter.(verifyServiceAdapter); ok {
		idleSec, _ := strictFiniteFloat(execCfg["idle_wait_seconds"])
		if idleSec <= 0 {
			idleSec = 5
		}
		if err := vs.VerifyService(ctx, time.Duration(idleSec*float64(time.Second))); err != nil {
			return nil, err
		}
	}
	baseline.Snapshot("identity.json", preRes.Identity)
	baseline.Event("run_stopped", "finalizing", nil, map[string]any{"reason": "plan_finished"}, nil)
	baseline.Seal()
	return baseline, nil
}

func prepareBaselineService(
	ctx context.Context,
	adapter adapters.Adapter,
	cfg map[string]any,
	baseline *BaselineJournal,
	lock *hostlock.Lock,
) error {
	adapterID := asString(asMap(cfg["engine"])["adapter"])
	var preProps map[string]any
	if adapters.ObservesBeforeIdle(adapterID) {
		var err error
		preProps, err = adapter.VerifyProperties(ctx, cfg)
		if err != nil {
			return err
		}
		baseline.Snapshot("service-properties.json", preProps)
	}
	idleSec, _ := strictFiniteFloat(asMap(cfg["execution"])["idle_wait_seconds"])
	if idleSec <= 0 {
		idleSec = 5
	}
	ready, err := observeBaselineIdle(ctx, adapter, time.Duration(idleSec*float64(time.Second)), baseline, "probe", nil)
	if err != nil {
		return err
	}
	if !ready {
		return &evidence.PreflightError{Code: "initial_service_not_idle"}
	}
	if _, err := runtime.CleanObserved(lock, adapter, nil, "", "", nil); err != nil {
		return err
	}
	if preProps == nil {
		props, err := adapter.VerifyProperties(ctx, cfg)
		if err != nil {
			return err
		}
		baseline.Snapshot("service-properties.json", props)
	}
	return nil
}

func observeBaselineIdle(
	ctx context.Context,
	adapter adapters.Adapter,
	timeout time.Duration,
	baseline *BaselineJournal,
	phase string,
	reqID any,
) (bool, error) {
	if runtime.IsNative(adapter) {
		return adapter.WaitReady(ctx, timeout, func(_ string, data any) {
			payload := asMap(data)
			if payload == nil {
				payload = map[string]any{}
			}
			baseline.Event("native_observed", phase, reqID, payload, nil)
		})
	}
	return adapter.WaitIdle(ctx, timeout, func(state string, data any) {
		baseline.Event("idle_observed", phase, reqID, adapters.IdleEvidence(adapter, state, data), nil)
	})
}

func runBaselineRequest(
	ctx context.Context,
	adapter adapters.Adapter,
	cfg, bundle map[string]any,
	baseline *BaselineJournal,
	lock *hostlock.Lock,
	scoringCtx *scoring.Context,
	red *redaction.Redactor,
	clk func() int64,
	phase, prompt string,
	caseDoc map[string]any,
	planIdx *int,
	ordinal int,
) (map[string]any, error) {
	execCfg := asMap(cfg["execution"])
	idleSec, _ := strictFiniteFloat(execCfg["idle_wait_seconds"])
	if idleSec <= 0 {
		idleSec = 5
	}
	idleTimeout := time.Duration(idleSec * float64(time.Second))
	if ready, err := observeBaselineIdle(ctx, adapter, idleTimeout, baseline, phase, nil); err != nil {
		return nil, err
	} else if !ready {
		return nil, &evidence.PreflightError{Code: "service_not_idle"}
	}
	key := fmt.Sprintf("%s-%s-%d", baseline.runID, phase, ordinal)
	body := adapter.RequestBody(cfg, prompt, true)
	if prep, ok := adapter.(prepareRequestAdapter); ok {
		var err error
		body, err = prep.PrepareRequest(body)
		if err != nil {
			return nil, err
		}
	}
	baseline.Snapshot(fmt.Sprintf("request-%s-%d.json", phase, ordinal), body)

	ep := asMap(cfg["endpoint"])
	epPID, _ := strictInt64(ep["server_pid"])
	epTicks, _ := strictInt64(ep["process_start_ticks"])
	if _, err := lock.MarkDirty(baseline.runID, asString(ep["url"]), epPID, epTicks, key, "run"); err != nil {
		return nil, err
	}

	msgs := body["messages"]
	if red != nil && len(red.Secrets()) > 0 {
		msgs = red.Clean(msgs)
	}
	msgSHA, err := evidence.MessagesSHA256(msgs)
	if err != nil {
		return nil, err
	}
	var cidVal, idxVal any
	if caseDoc != nil {
		cidVal = caseDoc["case_id"]
	}
	if planIdx != nil {
		idxVal = int64(*planIdx)
	}
	sendNS := clk()
	baseline.Event("request_started", phase, key, map[string]any{
		"case_id":    cidVal,
		"plan_index": idxVal,
		"attempt":    int64(1),
		"body": map[string]any{
			"model":           body["model"],
			"messages_sha256": msgSHA,
			"stream":          true,
			"generation":      cfg["generation"],
		},
	}, &sendNS)

	timeoutSec, _ := strictFiniteFloat(execCfg["timeout_seconds"])
	if timeoutSec <= 0 {
		timeoutSec = 180
	}
	emitFn := func(kind string, data map[string]any, ts int64) error {
		t := ts
		baseline.Event(kind, phase, key, data, &t)
		return nil
	}
	terminal, err := adapter.Generate(ctx, body, time.Duration(timeoutSec*float64(time.Second)), emitFn, nil)
	if err != nil {
		return nil, err
	}
	tSend, okS := strictInt64(terminal["t_send_ns"])
	tTerm, okT := strictInt64(terminal["t_terminal_ns"])
	if !okS {
		tSend = sendNS
		terminal["t_send_ns"] = tSend
	}
	if !okT || tTerm <= tSend {
		tTerm = tSend + 1
		terminal["t_terminal_ns"] = tTerm
	}
	baseline.Event("request_finished", phase, key, terminal, &tTerm)

	if phase == "formal" && caseDoc != nil {
		policy := asMap(bundle["answer_policy"])
		score, sErr := scoringCtx.Score(
			asString(caseDoc["case_id"]),
			asString(terminal["content"]),
			policy,
			scoring.ScorerVersion,
			asString(terminal["raw_finish_reason"]),
		)
		if sErr == nil {
			baseline.Event("score", "scoring", key, score, nil)
		}
	}
	if ready, err := observeBaselineIdle(ctx, adapter, idleTimeout, baseline, phase, key); err != nil {
		return nil, err
	} else if ready {
		if _, err := runtime.CleanObserved(lock, adapter, nil, baseline.runID, key, nil); err != nil {
			return nil, err
		}
	}
	return terminal, nil
}
