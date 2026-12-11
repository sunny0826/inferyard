package extensions

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/runtime"
)

type disabledSafetySensors struct{}

func (disabledSafetySensors) Metadata() map[string]any             { return map[string]any{"sources": []map[string]any{}} }
func (disabledSafetySensors) Collect(string, any) []map[string]any { return []map[string]any{} }
func (disabledSafetySensors) Close()                               {}

type v1Observer struct {
	mode           string
	root           string
	cfg            map[string]any
	bundle         map[string]any
	policy         map[string]any
	envFn          runtime.EnvironmentFunc
	extCPUFn       func() (float64, bool, error)
	clockNS        func() int64
	disableSensors bool

	store      *ExtensionJournal
	sampler    platforms.LiveSampler
	safety     *runtime.SafetyGuard
	intervalNS int64

	mu             sync.Mutex
	safetySeq      int64
	prevPeriodicNS *int64
	safetyErr      error
	stopSafety     chan struct{}
	safetyDone     chan struct{}
}

func newV1Observer(
	mode, root string,
	cfg, bundle, policy map[string]any,
	envFn runtime.EnvironmentFunc,
	extCPUFn func() (float64, bool, error),
	clockNS func() int64,
	disableSensors bool,
) *v1Observer {
	if envFn == nil {
		envFn = func(ctx context.Context) (map[string]any, error) {
			return platforms.EnvironmentSnapshot(ctx, nil)
		}
	}
	intervalS, ok := strictFiniteFloat(policy["interval_seconds"])
	if !ok || intervalS <= 0 {
		intervalS = 0.5
	}
	return &v1Observer{
		mode:           mode,
		root:           root,
		cfg:            cfg,
		bundle:         bundle,
		policy:         policy,
		envFn:          envFn,
		extCPUFn:       extCPUFn,
		clockNS:        resolveClock(clockNS),
		disableSensors: disableSensors,
		intervalNS:     int64(intervalS * 1e9),
	}
}

func (o *v1Observer) Open(ctx context.Context) error {
	if o.mode == "off" {
		return nil
	}
	store, err := OpenExtensionJournal(o.root, nil, o.clockNS)
	if err != nil {
		return err
	}
	o.store = store
	startEnv, err := o.envFn(ctx)
	if err != nil {
		return err
	}
	for _, snap := range [][2]any{
		{"config.frozen.json", o.cfg},
		{"bundle.json", o.bundle},
		{"environment.start.json", startEnv},
	} {
		if err := store.Snapshot(snap[0].(string), snap[1]); err != nil {
			return err
		}
	}
	o.sampler = platforms.NewResourceSampler(platforms.LiveSamplerOptions{
		Sink:             store,
		Config:           o.cfg,
		StartEnvironment: startEnv,
		ClockNS:          o.clockNS,
		DisableSensors:   o.disableSensors,
		EnvironmentFn: func(eCtx context.Context, _ map[string]any) (map[string]any, error) {
			return o.envFn(eCtx)
		},
	})
	safetyOpts := runtime.SafetyOptions{
		Policy:        o.policy,
		Budget:        map[string]any{},
		EnvironmentFn: o.envFn,
		ExternalCPUFn: o.extCPUFn,
		ClockNS:       o.clockNS,
	}
	if o.disableSensors {
		safetyOpts.Sensors = disabledSafetySensors{}
	}
	o.safety = runtime.NewSafetyGuard(o.cfg, nil, safetyOpts)
	if err := o.checkSafety(ctx, false); err != nil {
		return err
	}
	if err := o.sampler.Start(context.Background()); err != nil {
		return err
	}
	o.stopSafety = make(chan struct{})
	o.safetyDone = make(chan struct{})
	go o.safetyLoop(ctx)
	return nil
}

func (o *v1Observer) safetyLoop(ctx context.Context) {
	defer close(o.safetyDone)
	interval := time.Duration(o.intervalNS)
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	for {
		timer := time.NewTimer(interval)
		select {
		case <-o.stopSafety:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if err := o.checkSafety(ctx, true); err != nil {
			o.mu.Lock()
			if o.safetyErr == nil {
				o.safetyErr = err
			}
			o.mu.Unlock()
			return
		}
	}
}

func (o *v1Observer) checkSafety(ctx context.Context, periodic bool) error {
	if o.store == nil || o.safety == nil {
		return nil
	}
	started := o.clockNS()
	stage := "boundary"
	if periodic {
		stage = "periodic"
	}
	var gapVal any
	o.mu.Lock()
	if periodic {
		if o.prevPeriodicNS != nil {
			gapVal = started - *o.prevPeriodicNS
		}
		v := started
		o.prevPeriodicNS = &v
	}
	o.safetySeq++
	seq := o.safetySeq
	o.mu.Unlock()

	err := o.safety.Check(ctx, stage)
	outcome := "passed"
	var errDoc any
	if err != nil {
		outcome = "error"
		var pe *evidence.PreflightError
		if errors.As(err, &pe) {
			errDoc = map[string]any{"type": "PreflightError", "reason": pe.Code}
		} else {
			errDoc = map[string]any{"type": "RuntimeError", "reason": nil}
		}
	}
	_ = o.store.Observation("safety-checks.jsonl", map[string]any{
		"definition":             "safety_check_trace.v1",
		"run_id":                 o.store.RunID(),
		"clock_id":               o.store.ClockID(),
		"sequence":               seq,
		"utc":                    nowISO(),
		"check_started_ns":       started,
		"check_finished_ns":      o.clockNS(),
		"trigger":                stage,
		"configured_interval_ns": o.intervalNS,
		"periodic_start_gap_ns":  gapVal,
		"outcome":                outcome,
		"error":                  errDoc,
		"observation":            o.safety.Last(),
	})
	return err
}

func (o *v1Observer) Emit(kind string, data map[string]any) error {
	if o.store == nil {
		return nil
	}
	_, err := o.store.Event(kind, "formal", data["request_id"], data, nil)
	return err
}

func (o *v1Observer) Before(ctx context.Context, row map[string]any) error {
	if o.store == nil {
		return nil
	}
	o.mu.Lock()
	bgErr := o.safetyErr
	o.mu.Unlock()
	if bgErr != nil {
		return bgErr
	}
	if o.sampler != nil && !o.sampler.Alive() {
		if err := o.sampler.Stop(); err != nil {
			return err
		}
		return evidence.NewEvidenceError("sampler_stopped_early")
	}
	if err := o.checkSafety(ctx, false); err != nil {
		return err
	}
	reqID := asString(row["request_id"])
	o.sampler.SetPhase("formal", reqID)
	o.sampler.OnBoundary("before_request", reqID, nil)
	o.sampler.OnBoundary("request_start", reqID, nil)
	return o.Emit("request_started", row)
}

func (o *v1Observer) After(ctx context.Context, row map[string]any) error {
	if o.store == nil {
		return nil
	}
	o.sampler.OnBoundary("request_end", asString(row["request_id"]), nil)
	if err := o.checkSafety(ctx, false); err != nil {
		return err
	}
	return o.Emit("request_finished", row)
}

func (o *v1Observer) Close() error {
	if o.store == nil {
		return nil
	}
	var firstErr error
	if o.stopSafety != nil {
		close(o.stopSafety)
		<-o.safetyDone
	}
	if o.sampler != nil {
		if err := o.sampler.Stop(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if o.safety != nil {
		o.safety.Close()
	}
	o.mu.Lock()
	if o.safetyErr != nil && firstErr == nil {
		firstErr = o.safetyErr
	}
	o.mu.Unlock()
	if endEnv, err := o.envFn(context.Background()); err != nil {
		if firstErr == nil {
			firstErr = err
		}
	} else if sErr := o.store.Snapshot("environment.end.json", endEnv); sErr != nil && firstErr == nil {
		firstErr = sErr
	}
	if fErr := o.store.Flush(true); fErr != nil && firstErr == nil {
		firstErr = fErr
	}
	if sErr := o.store.Seal(nil); sErr != nil && firstErr == nil {
		firstErr = sErr
	}
	if cErr := o.store.Close(); cErr != nil && firstErr == nil {
		firstErr = cErr
	}
	return firstErr
}

func (o *v1Observer) DeferredEvidence() (map[string]any, error) {
	return nil, nil
}

func executeTotalV1(
	ctx context.Context,
	spec map[string]any,
	adapter *ExtensionTransport,
	root string,
	cfg, bundle map[string]any,
	guard *IndependentGuard,
	opts RunOptions,
	sink func(arms []map[string]any) error,
) ([]map[string]any, error) {
	clk := resolveClock(opts.ClockNS)
	caseIDs, _ := toStringSlice(spec["case_ids"])
	execCfg := asMap(cfg["execution"])
	idleWaitSec, _ := strictFiniteFloat(execCfg["idle_wait_seconds"])
	if idleWaitSec <= 0 {
		idleWaitSec = 5
	}
	idleWait := time.Duration(idleWaitSec * float64(time.Second))
	warmupCount, _ := strictInt64(execCfg["warmup_count"])

	workload := func(armCtx context.Context, obs totalArmObserver) ([]map[string]any, error) {
		v1Obs := obs.(*v1Observer)
		adapter.SetRecord(v1Obs.Emit)
		for i := int64(0); i < warmupCount; i++ {
			if guard.Stopped() {
				return nil, errors.New("independent_guard_stopped")
			}
			if _, err := guardedCall(armCtx, guard.StopCh(), func(c context.Context) (map[string]any, error) {
				return adapter.Infer(c, caseIDs[0], 0)
			}); err != nil {
				return nil, err
			}
			idle, err := adapter.WaitIdle(armCtx, 0, idleWait)
			if err != nil || !idle {
				return nil, errors.New("total_control_warmup_not_drained")
			}
		}
		rows := make([]map[string]any, 0, len(caseIDs))
		for i, cid := range caseIDs {
			if guard.Stopped() {
				break
			}
			row := map[string]any{"case_id": cid, "request_id": fmt.Sprintf("control-%d", i)}
			started := clk()
			if err := v1Obs.Before(armCtx, row); err != nil {
				return nil, err
			}
			res, err := guardedCall(armCtx, guard.StopCh(), func(c context.Context) (map[string]any, error) {
				return adapter.Infer(c, cid, 0)
			})
			if err != nil {
				return nil, err
			}
			idle, err := adapter.WaitIdle(armCtx, 0, idleWait)
			if err != nil || !idle {
				return nil, errors.New("total_control_slot_not_drained")
			}
			outDig, err := canonicalDigest(map[string]any{
				"answer": res["answer"],
				"usage":  res["usage"],
				"state":  res["state"],
			})
			if err != nil {
				return nil, err
			}
			row["state"] = res["state"]
			row["output_sha256"] = outDig
			if err := v1Obs.After(armCtx, row); err != nil {
				return nil, err
			}
			dur := clk() - started
			if dur <= 0 {
				dur = 1
			}
			row["duration_ns"] = dur
			rows = append(rows, row)
		}
		return rows, nil
	}

	return runTotalArms(
		ctx,
		spec,
		guard,
		func(mode string) totalArmObserver {
			return newV1Observer(mode, filepath.Join(root, "observer-arms"), cfg, bundle, guard.Policy(), opts.EnvironmentFn, opts.ExternalCPUFn, clk, opts.DisableSensors)
		},
		workload,
		clk,
		sink,
	)
}
