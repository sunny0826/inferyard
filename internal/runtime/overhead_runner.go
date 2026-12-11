package runtime

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
	"inferyard/internal/scoring"
)

// OverheadOptions configures ExecuteOverhead and RunOverhead for ABBA collector overhead preflights.
type OverheadOptions struct {
	PlanPath                 string
	TrialID                  string
	ToleranceRatio           float64
	FirstEventToleranceRatio *float64
	EngineRateToleranceRatio *float64
	BlockGapToleranceMS      *float64
	MaxWallSeconds           float64
	OutputRoot               string
	CommonObserver           bool
	BoundaryObserver         bool
	LiveEvents               *evidence.LiveEventEmitter
	LockPath                 string
	StatePath                string

	// Optional test hooks / dependency injection.
	AdapterFactory      AdapterFactoryFunc
	OnSamplerFactory    SamplerFactoryFunc
	OffSamplerFactory   SamplerFactoryFunc
	PreflightFn         PreflightFunc
	GuardFn             GuardFunc
	EnvironmentFn       EnvironmentFunc
	ScorerFn            ScorerFunc
	ProcessStartTicksFn func(pid int) (int64, error)
	ClockNS             func() int64
	ResourceCollector   string
	PlatformOS          string
	SourceIdentity      string
	DisableGPU          bool
	DisableSensors      bool
}

// ExecuteOverhead runs a frozen diagnostic ABBA collector overhead preflight and returns the CLI envelope,
// matching cli/src/inferyard/application/overhead.py and runtime/overhead_runner.py.
func ExecuteOverhead(ctx context.Context, opts OverheadOptions) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	result, outRoot, err := RunOverhead(ctx, opts)
	if err != nil {
		return mapTopLevelError(err)
	}
	return formatOverheadResult(result, outRoot)
}

// RunOverhead executes the bounded 4-arm ABBA collector preflight (off/on/on/off), writing
// protocol.json, trials.json, and result.json into a brand-new output directory.
func RunOverhead(ctx context.Context, opts OverheadOptions) (map[string]any, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	platformOS := opts.PlatformOS
	if platformOS == "" {
		platformOS = runtime.GOOS
	}
	if platformOS == "windows" && !hasOverheadCustomHooks(opts) {
		return nil, "", &evidence.PreflightError{Code: "windows_phase2_live_not_supported"}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if opts.PlanPath == "" || strings.ContainsRune(opts.PlanPath, '\x00') {
		return nil, "", evidence.NewEvidenceError("unsafe_evidence_path")
	}
	if err := rejectRawOutputSymlink(opts.OutputRoot); err != nil {
		return nil, "", err
	}

	planFile, err := resolvePlanFilePath(opts.PlanPath)
	if err != nil {
		return nil, "", err
	}
	frozen, err := config.ReadFrozenPlan(planFile)
	if err != nil {
		return nil, "", err
	}
	if err := requireExecutionSupport(frozen.Plan, frozen.Workloads); err != nil {
		return nil, "", err
	}
	trial, loaded, err := resolveOverheadTrial(frozen, opts.TrialID)
	if err != nil {
		return nil, "", err
	}

	sourceID := opts.SourceIdentity
	if sourceID == "" {
		sourceID = defaultToolSourceID()
	}
	protocol, err := buildOverheadProtocol(trial, loaded, sourceID, opts)
	if err != nil {
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	resolvedOut, trialsPath, err := initOverheadOutputDir(opts.OutputRoot, protocol)
	if err != nil {
		return nil, "", err
	}

	began := time.Now()
	trials := []map[string]any{}
	code, execErr := executeOverheadArms(ctx, overheadExecContext{
		frozen:     frozen,
		loaded:     loaded,
		protocol:   protocol,
		outRoot:    resolvedOut,
		trialsPath: trialsPath,
		sourceID:   sourceID,
		began:      began,
		opts:       opts,
		trials:     &trials,
	})
	return finalizeOverheadResult(resolvedOut, protocol, trials, code, began, execErr)
}

type overheadExecContext struct {
	frozen     *config.FrozenPlan
	loaded     *config.LoadedConfig
	protocol   map[string]any
	outRoot    string
	trialsPath string
	sourceID   string
	began      time.Time
	opts       OverheadOptions
	trials     *[]map[string]any
}

func executeOverheadArms(ctx context.Context, ec overheadExecContext) (int, error) {
	lock, err := acquireHostLock(ec.opts.LockPath, ec.opts.StatePath)
	if err != nil {
		return 0, err
	}
	defer func() { _ = lock.Release() }()

	code := 0
	scoringCtx := scoring.NewContext()
	for index, mode := range reporting.OverheadOrder {
		if ctx.Err() != nil {
			return 130, nil
		}
		remaining := ec.opts.MaxWallSeconds - time.Since(ec.began).Seconds()
		if remaining <= 0 {
			break
		}
		rem := remaining
		armOut := evidence.JoinRaw(ec.outRoot, fmt.Sprintf("%02d-%s", index+1, mode))
		outcome, runErr := RunTrial(ctx, TrialOptions{
			Plan:              ec.frozen.Plan,
			TrialID:           ec.opts.TrialID,
			Loaded:            ec.loaded,
			OutputRoot:        armOut,
			Diagnostic:        true,
			Dependencies:      buildOverheadDeps(mode, ec.opts),
			HostLock:          lock,
			WallBudgetSeconds: &rem,
			ScoringContext:    scoringCtx,
			SourceIdentity:    ec.sourceID,
			LiveEvents:        ec.opts.LiveEvents,
		})
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) || ctx.Err() != nil {
				return 130, nil
			}
			return code, runErr
		}
		code = outcome.Code
		entry, entryErr := buildOverheadTrialEntry(ec.outRoot, mode, ec.protocol, outcome)
		if entryErr != nil {
			return code, entryErr
		}
		*ec.trials = append(*ec.trials, entry)
		tb, mErr := canonicaljson.MarshalCompact(*ec.trials)
		if mErr != nil {
			return code, mErr
		}
		if wErr := evidence.AtomicBytes(ec.trialsPath, tb); wErr != nil {
			return code, wErr
		}
		if code != 0 {
			break
		}
	}
	return code, nil
}
