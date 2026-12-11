package runtime

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/internal/reporting"
)

// EngineFitRunOptions configures ExecuteEngineFitRun and provides optional test seams.
type EngineFitRunOptions struct {
	PlanPath        string
	Engine          string
	EndpointURL     string
	ServerPID       int
	ServedModel     string
	APIKeyEnv       string
	RecoveryConfirm string
	RecoveryNote    string
	OutDir          string
	LockPath        string
	StatePath       string
	ToolVersion     string

	// Optional test / DI seams.
	PlatformSystem      string
	HostIdentityFn      func() (map[string]any, error)
	RuntimeManifestFn   func(plan map[string]any) (map[string]any, error)
	BindServiceFn       func(engine, modelPath string, pid int, url string) (map[string]any, error)
	CheckServiceFn      func(binding map[string]any) error
	ResourceSnapshotFn  func(binding map[string]any) map[string]any
	TemperatureFn       func(ctx context.Context) ([]map[string]any, any)
	DiskFreeFn          func(path string) (int64, error)
	ProcessStartTicksFn func(pid int) (int64, error)
	ClientFactory       func(engine, origin, servedModel string, apiKey *string) (EngineFitClient, error)
	DrainTimeout        time.Duration
	GuardInterval       time.Duration
}

// ExecuteEngineFitRun runs a conservative serial engine-fit diagnostic against an externally
// started local service, sealing all artifacts verifiable by reporting.VerifyEngineFit.
func ExecuteEngineFitRun(ctx context.Context, opts EngineFitRunOptions) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return mapTopLevelError(err)
	}
	system := opts.PlatformSystem
	if system == "" {
		system = platforms.PlatformName()
	}
	if err := efValidateEnginePlatform(system, opts.Engine); err != nil {
		return mapTopLevelError(err)
	}
	plan, err := reporting.LoadEngineFitPlan(opts.PlanPath)
	if err != nil {
		return mapTopLevelError(err)
	}
	if err := efValidatePlanTargets(opts, plan, system); err != nil {
		return mapTopLevelError(err)
	}
	key, err := efResolveAPIKey(opts.APIKeyEnv)
	if err != nil {
		return mapTopLevelError(err)
	}
	lock, err := acquireHostLock(opts.LockPath, opts.StatePath)
	if err != nil {
		return mapTopLevelError(err)
	}
	defer func() { _ = lock.Release() }()

	code, run, details, err := efRunWithLock(ctx, opts, plan, system, key, lock)
	if err != nil {
		return mapTopLevelError(err)
	}
	runID := asString(run["run_id"])
	evDir := opts.OutDir
	completeness := asString(run["completeness"])
	lims := toStringSlice(run["limitations"])
	status := "stopped"
	switch code {
	case 0:
		status = "completed"
	case 130:
		status = "interrupted"
		if !slices.Contains(lims, "cancelled") {
			lims = append([]string{"cancelled"}, lims...)
		}
	}
	return RunResult{
		ExitCode:     code,
		Status:       status,
		Completeness: completeness,
		RunID:        &runID,
		EvidenceDir:  &evDir,
		Limitations:  lims,
		Details:      details,
	}
}

func efRunWithLock(
	ctx context.Context,
	opts EngineFitRunOptions,
	plan map[string]any,
	system string,
	key *string,
	lock *hostlock.Lock,
) (int, map[string]any, map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, nil, err
	}
	session, err := efPrepareSession(opts, plan, system, key, lock)
	if err != nil {
		return 0, nil, nil, err
	}
	client, err := efOpenClient(opts, session.origin, key)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = client.Close() }()

	if pinned := client.Origin(); pinned != "" {
		if u, uErr := url.Parse(pinned); uErr != nil || !strings.EqualFold(u.Hostname(), session.address) {
			return 0, nil, nil, &evidence.PreflightError{Code: "engine_fit_service_identity_changed"}
		}
	}
	service, err := client.Inspect(ctx)
	if err != nil {
		return 0, nil, nil, efMapPreflightTransport(err)
	}
	idle, err := client.Idle(ctx)
	if err != nil {
		return 0, nil, nil, efMapPreflightTransport(err)
	}
	if idleOK, _ := idle["idle"].(bool); !idleOK {
		return 0, nil, nil, &evidence.PreflightError{Code: "engine_not_idle"}
	}
	if err := session.checkFn(session.binding); err != nil {
		return 0, nil, nil, err
	}
	if session.recovering {
		if err := lock.MarkClean(); err != nil {
			return 0, nil, nil, err
		}
	}
	resolvedOut, err := evidence.ResolvePath(opts.OutDir)
	if err != nil {
		return 0, nil, nil, &evidence.PreflightError{Code: "output_directory_exists"}
	}
	parentDir := filepath.Dir(resolvedOut)
	if parentDir != "" && parentDir != "." && parentDir != resolvedOut {
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return 0, nil, nil, err
		}
	}
	guard := newEFGuard(session.binding, plan, parentDir, opts)
	initialSample, err := guard.check(ctx, "before_run")
	if err != nil {
		return 0, nil, nil, err
	}
	if err := os.Mkdir(resolvedOut, 0o700); err != nil {
		return 0, nil, nil, err
	}
	guard.outDir = resolvedOut

	rows := reporting.EngineFitRequestRows(plan)
	planBytes, err := canonicaljson.MarshalCompact(plan)
	if err != nil {
		return 0, nil, nil, evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(resolvedOut, "plan.json"), planBytes, false); err != nil {
		return 0, nil, nil, err
	}
	if err := efSnapshotRows(resolvedOut, rows); err != nil {
		return 0, nil, nil, err
	}
	run := efBuildFitRunDoc(session, service, idle, initialSample)
	if err := reporting.WriteEngineFitCheckpoint(resolvedOut, plan, run, rows); err != nil {
		return 0, nil, nil, err
	}
	code := efRunRows(ctx, session, client, guard, run, rows, resolvedOut)
	return efFinalizeRun(session, run, rows, code, resolvedOut)
}

func efOpenClient(opts EngineFitRunOptions, origin string, key *string) (EngineFitClient, error) {
	if opts.ClientFactory != nil {
		c, err := opts.ClientFactory(opts.Engine, origin, opts.ServedModel, key)
		return c, efMapPreflightTransport(err)
	}
	c, err := adapters.NewFitClient(opts.Engine, origin, opts.ServedModel, adapters.FitClientOptions{APIKey: key})
	if err != nil {
		return nil, efMapPreflightTransport(err)
	}
	return c, nil
}

func efMapPreflightTransport(err error) error {
	if err == nil {
		return nil
	}
	var fte *adapters.FitTransportError
	if errors.As(err, &fte) {
		return &evidence.PreflightError{Code: fte.Reason}
	}
	return err
}

func efSnapshotRows(outDir string, rows []map[string]any) error {
	raw, err := canonicaljson.MarshalCompact(rows)
	if err != nil {
		return evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	return evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(outDir, "requests.json"), raw, true)
}

func efRunRows(
	ctx context.Context,
	session *efSession,
	client EngineFitClient,
	guard *efGuard,
	run map[string]any,
	rows []map[string]any,
	outDir string,
) int {
	prompts := map[string]string{}
	for _, c := range asMapSlice(session.plan["cases"]) {
		prompts[asString(c["id"])] = asString(c["prompt"])
	}
	var current map[string]any
	for _, row := range rows {
		current = row
		if err := efExecuteRow(ctx, session, client, guard, run, rows, row, prompts, outDir); err != nil {
			return efRecordFitFailure(err, run, current, guard)
		}
		current = nil
	}
	curModel, err := session.manifestFn(session.plan)
	if err != nil {
		return efRecordFitFailure(err, run, nil, guard)
	}
	if !efCanonicalEqual(curModel, session.plan["model"]) {
		return efRecordFitFailure(&evidence.PreflightError{Code: "engine_fit_model_changed"}, run, nil, guard)
	}
	return 0
}

func efExecuteRow(
	ctx context.Context,
	session *efSession,
	client EngineFitClient,
	guard *efGuard,
	run map[string]any,
	rows []map[string]any,
	row map[string]any,
	prompts map[string]string,
	outDir string,
) error {
	reqID := asString(row["request_id"])
	sample, err := guard.check(ctx, "before:"+reqID)
	if err != nil {
		return err
	}
	run["resources"] = append(run["resources"].([]map[string]any), sample)
	idleBefore, err := client.Idle(ctx)
	if err != nil {
		return err
	}
	sample["idle"] = session.redactor.Clean(idleBefore)
	if ok, _ := idleBefore["idle"].(bool); !ok {
		return &evidence.PreflightError{Code: "engine_not_idle"}
	}
	row["status"] = "invalid"
	row["reason"] = "request_in_flight"
	if err := efSnapshotRows(outDir, rows); err != nil {
		return err
	}
	if _, err := session.lock.MarkDirty(
		asString(run["run_id"]), session.origin, session.pid, session.startTicks, reqID, "engine-fit",
	); err != nil {
		return err
	}
	resp, err := efGuardedCompletion(ctx, client, prompts[asString(row["case_id"])], asMap(session.plan["parameters"]), guard)
	if err != nil {
		return err
	}
	row["status"] = "completed"
	row["reason"] = nil
	row["response"] = session.redactor.Clean(resp)
	if session.redactor.Changed() {
		lims := run["limitations"].([]string)
		if !slices.Contains(lims, "output_credential_redacted") {
			run["limitations"] = append(lims, "output_credential_redacted")
		}
	}
	if err := efSnapshotRows(outDir, rows); err != nil {
		return err
	}
	if err := session.checkFn(session.binding); err != nil {
		return err
	}
	idleAfter, err := efCompletedIdle(ctx, client, guard, session.opts.DrainTimeout)
	if err != nil {
		return err
	}
	if err := session.lock.MarkClean(); err != nil {
		return err
	}
	afterSample, err := guard.check(ctx, "after:"+reqID)
	if err != nil {
		return err
	}
	afterSample["idle"] = session.redactor.Clean(idleAfter)
	run["resources"] = append(run["resources"].([]map[string]any), afterSample)
	return nil
}

func efFinalizeRun(
	session *efSession,
	run map[string]any,
	rows []map[string]any,
	code int,
	outDir string,
) (int, map[string]any, map[string]any, error) {
	if run["stop_reason"] != nil {
		for _, row := range rows {
			if row["status"] == "not_executed" {
				row["reason"] = run["stop_reason"]
			}
		}
	}
	run["counts"] = reporting.EngineFitRequestCounts(rows)
	if code == 0 {
		run["completeness"] = "complete"
	} else {
		run["completeness"] = "incomplete"
	}
	if session.lock.State().Dirty {
		run["limitations"] = append(run["limitations"].([]string), "dirty_service_requires_manual_restart_and_recovery")
	}
	if err := reporting.SealEngineFitRun(outDir, session.plan, run, rows); err != nil {
		if !session.lock.State().Dirty && len(rows) > 0 {
			lastID := asString(rows[len(rows)-1]["request_id"])
			_, _ = session.lock.MarkDirty(
				asString(run["run_id"]), session.origin, session.pid, session.startTicks, lastID, "engine-fit",
			)
		}
		return 0, nil, nil, err
	}
	details := map[string]any{
		"counts":                           run["counts"],
		"stop_reason":                      run["stop_reason"],
		"performance_comparison_qualified": false,
	}
	if st := session.lock.State(); st.Dirty {
		details["recovery_token"] = st.DirtyToken
	}
	return code, run, details, nil
}
