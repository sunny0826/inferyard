package runtime

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

// PrepareLengthOptions configures ExecutePrepareLength and PrepareLength.
type PrepareLengthOptions struct {
	ConfigPath     string
	SpecPath       string
	OutDir         string
	EndpointURL    string
	ServerPID      *int
	APIKeyEnv      string
	ServiceBinding string
	LockPath       string
	StatePath      string

	// Optional test hooks / dependency injection.
	AdapterFactory      AdapterFactoryFunc
	PreflightFn         PreflightFunc
	GuardFn             GuardFunc
	EnvironmentFn       EnvironmentFunc
	ProcessStartTicksFn func(pid int) (int64, error)
	ClockNS             func() int64
	PlatformOS          string
	SourceIdentity      string
	WallTimeoutOverride time.Duration
}

// ExecutePrepareLength runs `inferyard prepare-length` and returns the CLI command envelope,
// matching cli/src/inferyard/application/dispatch.py and application/execution.py.
func ExecutePrepareLength(ctx context.Context, opts PrepareLengthOptions) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	result, promptPresent, outDir, err := PrepareLength(ctx, opts)
	if err != nil {
		return mapTopLevelError(err)
	}
	code := 3
	if asString(result["status"]) == "matched" {
		code = 0
	}
	completeness := "incomplete"
	if promptPresent {
		completeness = "complete"
	}
	evDir := outDir
	return RunResult{
		ExitCode:     code,
		Status:       asString(result["status"]),
		Completeness: completeness,
		EvidenceDir:  &evDir,
		Limitations:  toStringSlice(result["limitations"]),
		Details:      result,
	}
}

// PrepareLength executes operator-bound length preparation (management calls only) and seals
// all preparation artifacts + preparation-manifest.json into opts.OutDir.
func PrepareLength(ctx context.Context, opts PrepareLengthOptions) (map[string]any, bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	platformOS := opts.PlatformOS
	if platformOS == "" {
		platformOS = runtime.GOOS
	}
	if platformOS == "windows" && opts.AdapterFactory == nil && opts.PreflightFn == nil {
		return nil, false, "", &evidence.PreflightError{Code: "windows_phase2_live_not_supported"}
	}
	if err := ctx.Err(); err != nil {
		return nil, false, "", err
	}
	if opts.SpecPath == "" || strings.ContainsRune(opts.SpecPath, '\x00') ||
		opts.ConfigPath == "" || strings.ContainsRune(opts.ConfigPath, '\x00') {
		return nil, false, "", evidence.NewEvidenceError("unsafe_evidence_path")
	}
	if err := rejectRawOutputSymlink(opts.OutDir); err != nil {
		return nil, false, "", err
	}

	specPath, err := evidence.ResolvePath(opts.SpecPath)
	if err != nil {
		return nil, false, "", err
	}
	configPath, err := evidence.ResolvePath(opts.ConfigPath)
	if err != nil {
		return nil, false, "", err
	}
	spec, err := evidence.ReadJSONObject(specPath)
	if err != nil {
		return nil, false, "", err
	}
	parsedSpec, err := parseLengthSpec(spec)
	if err != nil {
		return nil, false, "", err
	}

	loaded, err := config.LoadConfigWithBundle(configPath)
	if err != nil {
		return nil, false, "", err
	}
	bound, binding, err := BindService(ctx, loaded, ServiceBindOptions{
		EndpointURL:        opts.EndpointURL,
		ServerPID:          opts.ServerPID,
		APIKeyEnv:          opts.APIKeyEnv,
		ServiceBindingPath: opts.ServiceBinding,
		ProcessStartTicks:  opts.ProcessStartTicksFn,
	})
	if err != nil {
		return nil, false, "", err
	}
	cfg := compactCopyMap(bound.Config)
	maxTokens, _ := strictInt64(asMap(cfg["generation"])["max_tokens"])
	ctxSize, _ := strictInt64(asMap(cfg["conditions"])["context_size"])
	if parsedSpec.targetTokens+parsedSpec.toleranceTokens+maxTokens > ctxSize {
		return nil, false, "", &evidence.PreflightError{Code: "declared_length_context_budget_exceeded"}
	}
	secret, err := resolveSecret(cfg)
	if err != nil {
		return nil, false, "", err
	}

	lock, err := acquireHostLock(opts.LockPath, opts.StatePath)
	if err != nil {
		return nil, false, "", err
	}
	defer func() { _ = lock.Release() }()
	if lock.State().Dirty {
		return nil, false, "", &evidence.PreflightError{Code: "length_preparation_requires_clean_service"}
	}

	svc, err := prepareLengthService(ctx, cfg, bound.Bundle, spec, secret, opts)
	if err != nil {
		return nil, false, "", err
	}
	defer func() { _ = svc.adapter.Close() }()

	if err := ctx.Err(); err != nil {
		return nil, false, "", err
	}
	outDir, err := createFreshOutputDir(opts.OutDir, []string{specPath, bound.Source})
	if err != nil {
		return nil, false, "", err
	}
	idWithFiles := compactCopyMap(svc.identity)
	idWithFiles["files"] = fileIdentitiesToMaps(svc.files)
	if err := writePrepareLengthInitialArtifacts(outDir, spec, cfg, binding, svc.props, idWithFiles); err != nil {
		return nil, false, outDir, err
	}

	fitRes, err := runLengthSearch(ctx, outDir, cfg, parsedSpec, svc, opts.WallTimeoutOverride)
	if err != nil {
		return nil, false, outDir, err
	}
	if err := ctx.Err(); err != nil {
		return nil, false, outDir, err
	}
	return finalizePrepareLengthOutputs(outDir, fitRes, opts.SourceIdentity)
}

type preparedLengthService struct {
	adapter  adapters.Adapter
	guardFn  GuardFunc
	guardCfg map[string]any
	identity map[string]any
	files    []config.FileIdentity
	props    map[string]any
}

func runLengthSearch(
	ctx context.Context,
	outDir string,
	cfg map[string]any,
	parsedSpec parsedLengthSpec,
	svc *preparedLengthService,
	wallOverride time.Duration,
) (FitLengthResult, error) {
	trace := []map[string]any{}
	probesPath := evidence.JoinRaw(outDir, "probes.json")
	counter := func(probeCtx context.Context, prompt string) (map[string]any, error) {
		if err := svc.guardFn(probeCtx, svc.guardCfg, svc.files); err != nil {
			return nil, err
		}
		measurement, err := CountTemplate(probeCtx, svc.adapter, cfg, prompt)
		if err != nil {
			return nil, err
		}
		if err := svc.guardFn(probeCtx, svc.guardCfg, svc.files); err != nil {
			return nil, err
		}
		return measurement, nil
	}
	observe := func(record map[string]any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		trace = append(trace, record)
		raw, mErr := canonicaljson.MarshalCompact(trace)
		if mErr != nil {
			return mErr
		}
		return evidence.AtomicBytes(probesPath, raw)
	}

	wallLimit := time.Duration(parsedSpec.maxWallSeconds) * time.Second
	if wallOverride > 0 {
		wallLimit = wallOverride
	}
	wallCtx, cancelWall := context.WithTimeout(ctx, wallLimit)
	defer cancelWall()

	fitRes, fitErr := fitLengthParsed(wallCtx, parsedSpec, counter, observe)
	if fitErr != nil {
		if ctx.Err() != nil {
			return FitLengthResult{}, ctx.Err()
		}
		if errors.Is(fitErr, context.DeadlineExceeded) || errors.Is(wallCtx.Err(), context.DeadlineExceeded) {
			return FitLengthResult{Status: "wall_budget_exhausted", Probes: trace}, nil
		}
		return FitLengthResult{}, fitErr
	}
	return fitRes, nil
}

func prepareLengthService(
	ctx context.Context,
	cfg, bundle, spec map[string]any,
	secret string,
	opts PrepareLengthOptions,
) (*preparedLengthService, error) {
	defaultPreflight := opts.PreflightFn == nil
	preflightFn := opts.PreflightFn
	if preflightFn == nil {
		preflightFn = StaticPreflight
	}
	ticksFn := opts.ProcessStartTicksFn
	if ticksFn == nil {
		ticksFn = platforms.ProcessStartTicks
	}
	var envWrap func(context.Context, map[string]any) (map[string]any, error)
	if opts.EnvironmentFn != nil {
		envFn := opts.EnvironmentFn
		envWrap = func(eCtx context.Context, _ map[string]any) (map[string]any, error) {
			return envFn(eCtx)
		}
	}
	pfRes, err := preflightFn(ctx, cfg, PreflightOptions{
		Bundle:            bundle,
		ProcessStartTicks: ticksFn,
		EnvironmentFn:     envWrap,
	})
	if err != nil {
		return nil, err
	}
	identity := compactCopyMap(pfRes.Identity)
	origin := asString(identity["origin"])
	if origin == "" {
		origin = asString(asMap(cfg["endpoint"])["url"])
	}
	adapterFactory := opts.AdapterFactory
	if adapterFactory == nil {
		adapterFactory = defaultAdapterFactory
	}
	clk := opts.ClockNS
	if clk == nil {
		clk = adapters.MonotonicNS
	}
	adapter, err := adapterFactory(cfg, adapters.Options{
		Origin: origin, Secret: secret, Clock: clk, StartTicks: ticksFn,
	})
	if err != nil {
		return nil, err
	}
	closeOnErr := true
	defer func() {
		if closeOnErr {
			_ = adapter.Close()
		}
	}()

	guardFn := opts.GuardFn
	if guardFn == nil {
		if defaultPreflight {
			guardFn = defaultGuard
		} else {
			guardFn = filesOnlyGuard
		}
	}
	if evidence.IsLocalConfig(cfg) && defaultPreflight && opts.GuardFn == nil {
		if seeder, ok := adapter.(seedBindingAdapter); ok && asMap(identity["process"]) != nil {
			seeder.SeedVerifiedBinding(cfg, asMap(identity["process"]))
		}
	}
	guardCfg := transportConfig(cfg, adapter)
	if err := guardFn(ctx, guardCfg, pfRes.Files); err != nil {
		return nil, err
	}
	if red := adapter.Redactor(); red != nil && red.ContainsSecret(spec) {
		return nil, evidence.NewEvidenceError("length_spec_contains_redacted_input")
	}
	props, err := adapter.VerifyProperties(ctx, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if tid := adapter.TemplateIdentity(); tid != nil {
		identity["template_identity"] = tid
	}
	idleSec, _ := asFloat64(asMap(cfg["execution"])["idle_wait_seconds"])
	idle, err := adapter.WaitIdle(ctx, durationFromSeconds(idleSec), nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if !idle {
		return nil, &evidence.PreflightError{Code: "length_preparation_service_not_idle"}
	}
	closeOnErr = false
	return &preparedLengthService{
		adapter: adapter, guardFn: guardFn, guardCfg: guardCfg,
		identity: identity, files: pfRes.Files, props: props,
	}, nil
}
