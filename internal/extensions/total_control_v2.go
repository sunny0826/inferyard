package extensions

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/redaction"
	"inferyard/internal/reporting"
	"inferyard/internal/runtime"
	"inferyard/internal/scoring"
)

type discoverAdapter interface {
	Discover(ctx context.Context, cfg map[string]any) (map[string]any, error)
}

type v2ArmObserver struct {
	mode        string
	index       int
	plan        map[string]any
	parentStore *ExtensionJournal
	baseline    *BaselineJournal
	trialPath   string
}

func (a *v2ArmObserver) Open(_ context.Context) error { return nil }
func (a *v2ArmObserver) Close() error                 { return nil }

func (a *v2ArmObserver) DeferredEvidence() (map[string]any, error) {
	ident := map[string]any{
		"measurement_path":  "run_trial.v1",
		"trial_plan_sha256": a.plan["plan_sha256"],
	}
	if a.mode == "off" && a.baseline != nil {
		filename := fmt.Sprintf("baseline-%d.json", a.index)
		if err := a.parentStore.Snapshot(filename, a.baseline.Buffer()); err != nil {
			return nil, err
		}
		ident["baseline_path"] = filename
	} else if a.trialPath != "" {
		rel, err := filepath.Rel(a.parentStore.Path(), a.trialPath)
		if err != nil {
			return nil, err
		}
		manifestPath, err := evidence.LocalFile(a.trialPath, "manifest.json")
		if err != nil {
			return nil, err
		}
		sha, _, err := evidence.SHA256File(manifestPath)
		if err != nil {
			return nil, err
		}
		ident["trial_path"] = filepath.ToSlash(rel)
		ident["trial_manifest_sha256"] = sha
	}
	return ident, nil
}

func executeTotalV2(
	ctx context.Context,
	spec, trialPlan map[string]any,
	loaded *config.LoadedConfig,
	secret string,
	red *redaction.Redactor,
	parentStore *ExtensionJournal,
	lock *hostlock.Lock,
	guard *IndependentGuard,
	sourceID string,
	opts RunOptions,
) ([]map[string]any, error) {
	clk := resolveClock(opts.ClockNS)
	scoringCtx := scoring.NewContext()
	maxWallSec, _ := strictFiniteFloat(spec["max_wall_seconds"])
	caseOrder, _ := toStringSlice(spec["case_ids"])
	trialID := asString(spec["trial_id"])
	armsRoot := filepath.Join(parentStore.Path(), "observer-arms")

	armIndex := 0
	observerFactory := func(mode string) totalArmObserver {
		armIndex++
		return &v2ArmObserver{
			mode:        mode,
			index:       armIndex,
			plan:        trialPlan,
			parentStore: parentStore,
		}
	}

	deps := &runtime.TrialDependencies{
		Preflight:         opts.PreflightFn,
		Adapter:           opts.AdapterFactory,
		Sampler:           opts.SamplerFactory,
		Guard:             opts.GuardFn,
		Environment:       opts.EnvironmentFn,
		ProcessStartTicks: opts.ProcessStartTicksFn,
		LockPath:          opts.LockPath,
		StatePath:         opts.StatePath,
		ClockNS:           clk,
	}

	workload := func(armCtx context.Context, obs totalArmObserver) ([]map[string]any, error) {
		if guard.Stopped() {
			return nil, evidence.NewEvidenceError("total_control_common_guard_stopped")
		}
		arm := obs.(*v2ArmObserver)
		var rawRequests []map[string]any
		if arm.mode == "on" {
			wb := maxWallSec
			outcome, err := runtime.RunTrial(armCtx, runtime.TrialOptions{
				Plan:              trialPlan,
				TrialID:           trialID,
				Loaded:            loaded,
				OutputRoot:        armsRoot,
				Dependencies:      deps,
				HostLock:          lock,
				WallBudgetSeconds: &wb,
				ScoringContext:    scoringCtx,
				SourceIdentity:    sourceID,
			})
			if err != nil {
				return nil, err
			}
			arm.trialPath = outcome.Path
			if outcome.Code != 0 || guard.Stopped() || outcome.Trial == nil {
				return nil, evidence.NewEvidenceError("total_control_formal_trial_incomplete")
			}
			rawRequests = outcome.Trial.Requests
		} else {
			baseline, err := runBaselineOffArm(
				armCtx, trialPlan, caseOrder, loaded.Config, loaded.Bundle,
				secret, red, lock, guard, scoringCtx, opts,
			)
			if err != nil {
				return nil, err
			}
			arm.baseline = baseline
			if guard.Stopped() {
				return nil, evidence.NewEvidenceError("total_control_formal_trial_incomplete")
			}
			rawRequests = baseline.Requests()
		}
		rows := projectedArmRequests(rawRequests)
		for _, r := range rows {
			if r["state"] != "completed" || r["output_sha256"] == nil {
				return nil, evidence.NewEvidenceError("total_control_formal_output_incomplete")
			}
		}
		return rows, nil
	}

	return runTotalArms(
		ctx,
		spec,
		guard,
		observerFactory,
		workload,
		clk,
		func(arms []map[string]any) error {
			_, err := parentStore.Event("control_checkpoint", "formal", nil, map[string]any{"arms": arms}, nil)
			return err
		},
	)
}

func liveComplete(
	ctx context.Context,
	plan map[string]any,
	loaded *config.LoadedConfig,
	outDir, sourceID string,
	opts RunOptions,
) (string, map[string]any, error) {
	cfg := deepCopyMap(loaded.Config)
	bundle := deepCopyMap(loaded.Bundle)
	spec := asMap(plan["spec"])
	trialPlan, err := readTrialPlan(spec, cfg, bundle)
	if err != nil {
		return "", nil, err
	}
	secret, red, err := prepareLiveRedactor(cfg, []any{plan, cfg, bundle, trialPlan}, false)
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
	store, err := OpenExtensionJournal(outDir, red, clk)
	if err != nil {
		return "", nil, err
	}

	var guard *IndependentGuard
	var guardWatchCancel context.CancelFunc
	defer func() {
		if guardWatchCancel != nil {
			guardWatchCancel()
		}
		if guard != nil && guard.Alive() {
			_ = guard.Close()
		}
		if !store.Sealed() {
			drained := cleanupCompleteService(cfg, secret, lock, opts)
			var guardEv any
			if guard != nil && guard.ExitCode() == 0 {
				if ev, eErr := guard.Evidence(); eErr == nil {
					guardEv = ev
				}
			}
			_ = writeStopSnapshot(store, drained, map[string]any{"guardian": guardEv})
		}
		_ = store.Close()
	}()

	if err := writeLiveSnapshots(store, sourceID, plan, cfg, bundle, preRes.Identity, [2]any{"measurement-plan.json", trialPlan}); err != nil {
		return "", nil, err
	}
	guard, err = NewIndependentGuard(filepath.Join(store.Path(), "guardian.jsonl"), cfg, opts.GuardPolicy, GuardOptions{
		CommandFactory:    opts.GuardCommandFactory,
		ProcessStartTicks: opts.ProcessStartTicksFn,
		BootIDFn:          opts.BootIDFn,
	})
	if err != nil {
		return "", nil, err
	}
	if err := guard.Start(ctx); err != nil {
		return "", nil, err
	}
	if guard.Stopped() {
		return "", nil, evidence.NewEvidenceError("extension_independent_guard_stopped")
	}

	armCtx, cancelArms := context.WithCancel(ctx)
	guardWatchCancel = cancelArms
	go func() {
		select {
		case <-guard.StopCh():
			cancelArms()
		case <-armCtx.Done():
		}
	}()

	arms, err := executeTotalV2(armCtx, spec, trialPlan, loaded, secret, red, store, lock, guard, sourceID, opts)
	cancelArms()
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, err
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if err := guard.Close(); err != nil {
		return "", nil, err
	}
	if guard.Unsafe() || guard.ExitCode() != 0 {
		return "", nil, evidence.NewEvidenceError("extension_safety_stop_or_drain_incomplete")
	}
	guardEv, err := guard.Evidence()
	if err != nil {
		return "", nil, err
	}
	packet := map[string]any{
		"spec":          spec,
		"rows":          arms,
		"evidence_kind": "live",
		"guard":         guardEv,
	}
	return finalizeLivePacket(store, lock, packet)
}

func cleanupCompleteService(cfg map[string]any, secret string, lock *hostlock.Lock, opts RunOptions) bool {
	factory := opts.AdapterFactory
	if factory == nil {
		factory = adapters.BuildAdapter
	}
	adapter, err := factory(cfg, adapters.Options{
		Origin:     asString(asMap(cfg["endpoint"])["url"]),
		Secret:     secret,
		Transport:  opts.HTTPTransport,
		StartTicks: opts.ProcessStartTicksFn,
	})
	if err != nil || adapter == nil {
		return false
	}
	defer func() { _ = adapter.Close() }()

	cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var ready bool
	if runtime.IsNative(adapter) {
		if disc, ok := adapter.(discoverAdapter); ok {
			if _, err := disc.Discover(cleanCtx, cfg); err != nil {
				return false
			}
		}
		ready, err = adapter.WaitReady(cleanCtx, 5*time.Second, nil)
	} else {
		ready, err = adapter.WaitIdle(cleanCtx, 5*time.Second, nil)
	}
	if err != nil || !ready {
		return false
	}
	old := lock.State()
	ep := asMap(cfg["endpoint"])
	epPID, _ := strictInt64(ep["server_pid"])
	epTicks, _ := strictInt64(ep["process_start_ticks"])
	if old.Dirty && (old.ServerPID != epPID || old.ProcessStartTicks != epTicks) {
		return false
	}
	if _, err := runtime.CleanObserved(lock, adapter, nil, "", "", nil); err != nil {
		return false
	}
	return true
}

// Keep reporting referenced only via liveComplete/finalizeLivePacket.
var _ = reporting.ReduceExtensionPacket
