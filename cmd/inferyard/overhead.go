package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"inferyard/internal/evidence"
	rt "inferyard/internal/runtime"
)

func runOverhead(args []string) int {
	fs := flag.NewFlagSet("overhead", flag.ContinueOnError)
	planFlag := fs.String("plan", "", "frozen plan directory or plan.json path (required)")
	trialFlag := fs.String("trial", "", "trial_id from frozen plan (required)")
	tolRatioFlag := fs.Float64("tolerance-ratio", 0, "maximum tolerable overhead ratio (required)")
	firstEventTolFlag := fs.Float64("first-event-tolerance-ratio", 0, "optional first-event latency overhead tolerance ratio")
	engineRateTolFlag := fs.Float64("engine-rate-tolerance-ratio", 0, "optional engine rate overhead tolerance ratio")
	blockGapTolFlag := fs.Float64("block-gap-tolerance-ms", 0, "optional block gap overhead tolerance in ms")
	maxWallFlag := fs.Float64("max-wall-seconds", 0, "maximum wall-clock seconds for ABBA preflight (required)")
	outputRootFlag := fs.String("output-root", "", "new output directory for overhead evidence (required)")
	commonObsFlag := fs.Bool("common-observer", false, "keep environment observer in both arms; measures incremental resource cost only")
	boundaryObsFlag := fs.Bool("boundary-observer", false, "use outside-request guards in both arms; disable all in-request sampling in off arms")
	if code, ok := parseFlagSet(fs, "overhead", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("overhead", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(
		fs, "overhead",
		boolFlagCheck{"common-observer", commonObsFlag},
		boolFlagCheck{"boundary-observer", boundaryObsFlag},
	); !ok {
		return code
	}
	if !flagWasSet(fs, "plan") || !flagWasSet(fs, "trial") ||
		!flagWasSet(fs, "tolerance-ratio") || !flagWasSet(fs, "max-wall-seconds") ||
		!flagWasSet(fs, "output-root") {
		return emitArgumentError(
			"overhead",
			"--plan, --trial, --tolerance-ratio, --max-wall-seconds, and --output-root are required",
		)
	}
	if flagWasSet(fs, "common-observer") && flagWasSet(fs, "boundary-observer") {
		return emitArgumentError("overhead", "arguments --common-observer and --boundary-observer are mutually exclusive")
	}

	var firstEventTol, engineRateTol, blockGapTol *float64
	if flagWasSet(fs, "first-event-tolerance-ratio") {
		v := *firstEventTolFlag
		firstEventTol = &v
	}
	if flagWasSet(fs, "engine-rate-tolerance-ratio") {
		v := *engineRateTolFlag
		engineRateTol = &v
	}
	if flagWasSet(fs, "block-gap-tolerance-ms") {
		v := *blockGapTolFlag
		blockGapTol = &v
	}

	planPath := *planFlag
	if planPath != "" {
		resolvedPlan, err := resolveExecPath(planPath)
		if err != nil {
			return emitExecIOError("overhead")
		}
		planPath = resolvedPlan
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := rt.ExecuteOverhead(ctx, rt.OverheadOptions{
		PlanPath:                 planPath,
		TrialID:                  *trialFlag,
		ToleranceRatio:           *tolRatioFlag,
		FirstEventToleranceRatio: firstEventTol,
		EngineRateToleranceRatio: engineRateTol,
		BlockGapToleranceMS:      blockGapTol,
		MaxWallSeconds:           *maxWallFlag,
		OutputRoot:               *outputRootFlag,
		CommonObserver:           *commonObsFlag,
		BoundaryObserver:         *boundaryObsFlag,
		LiveEvents:               evidence.NewLiveEventEmitter(nil),
	})
	return emitRuntimeResult("overhead", res)
}
