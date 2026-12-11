package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/reporting"
)

var (
	efEnvNameRe = regexp.MustCompile(`\A[A-Za-z_][A-Za-z0-9_]*\z`)

	efRunBaseLimitations = []string{
		"diagnostic_requests_not_formal_benchmark_scores",
		"no_independent_effective_parameters_or_template_verification",
		"engine_version_is_server_reported_not_full_dependency_identity",
		"model_binding_is_startup_directory_not_observed_gpu_residency",
		"client_latency_without_observer_overhead_qualification",
		"resource_boundary_samples_not_request_peaks",
		"process_tree_rss_may_double_count_shared_pages",
		"gpu_memory_and_energy_not_collected",
		"no_winner_or_speedup_claim",
	}
)

// EngineFitClient is the transport interface implemented by *adapters.FitClient.
type EngineFitClient interface {
	Origin() string
	Inspect(ctx context.Context) (map[string]any, error)
	Idle(ctx context.Context) (map[string]any, error)
	Complete(ctx context.Context, prompt string, maxTokens int, timeoutSeconds float64) (map[string]any, error)
	Close() error
}

type efGuard struct {
	binding       map[string]any
	parameters    map[string]any
	outDir        string
	lastSample    map[string]any
	checkService  func(map[string]any) error
	snapshotRes   func(map[string]any) map[string]any
	collectTemps  func(context.Context) ([]map[string]any, any)
	diskFree      func(string) (int64, error)
	guardInterval time.Duration
}

func newEFGuard(binding, plan map[string]any, outDir string, opts EngineFitRunOptions) *efGuard {
	checkFn := opts.CheckServiceFn
	if checkFn == nil {
		checkFn = platforms.EngineFitCheckService
	}
	resFn := opts.ResourceSnapshotFn
	if resFn == nil {
		resFn = platforms.EngineFitResourceSnapshot
	}
	tempFn := opts.TemperatureFn
	if tempFn == nil {
		tempFn = platforms.EngineFitCollectTemperatures
	}
	diskFn := opts.DiskFreeFn
	if diskFn == nil {
		diskFn = platforms.DiskFreeBytes
	}
	interval := opts.GuardInterval
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	return &efGuard{
		binding:       binding,
		parameters:    asMap(plan["parameters"]),
		outDir:        outDir,
		checkService:  checkFn,
		snapshotRes:   resFn,
		collectTemps:  tempFn,
		diskFree:      diskFn,
		guardInterval: interval,
	}
}

func (g *efGuard) check(ctx context.Context, phase string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.lastSample = nil
	if err := g.checkService(g.binding); err != nil {
		return nil, err
	}
	sample := g.snapshotRes(g.binding)
	temps, tempReason := g.collectTemps(ctx)
	diskFree, err := g.diskFree(g.outDir)
	if err != nil {
		return nil, err
	}
	full := make(map[string]any, len(sample)+4)
	for k, v := range sample {
		full[k] = v
	}
	full["phase"] = phase
	full["disk_free_bytes"] = diskFree
	full["temperature_samples"] = temps
	full["temperature_missing_reason"] = tempReason
	g.lastSample = full

	if memThresh, hasThresh := strictInt64(g.parameters["min_free_memory_bytes"]); hasThresh {
		avail, hasAvail := strictInt64(full["memory_available_bytes"])
		if !hasAvail {
			return nil, &evidence.PreflightError{Code: "system_memory_unavailable"}
		}
		if avail < memThresh {
			return nil, &evidence.PreflightError{Code: "memory_safety_threshold_reached"}
		}
	}
	if diskThresh, ok := strictInt64(g.parameters["min_free_disk_bytes"]); ok && diskFree < diskThresh {
		return nil, &evidence.PreflightError{Code: "disk_safety_threshold_reached"}
	}
	return full, nil
}

func efGuardedCompletion(
	ctx context.Context,
	client EngineFitClient,
	prompt string,
	params map[string]any,
	guard *efGuard,
) (map[string]any, error) {
	maxTokens, _ := strictInt64(params["max_tokens"])
	timeoutSec, _ := asFloat64(params["request_timeout_seconds"])

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type compOutcome struct {
		resp map[string]any
		err  error
	}
	doneCh := make(chan compOutcome, 1)
	go func() {
		resp, err := client.Complete(reqCtx, prompt, int(maxTokens), timeoutSec)
		doneCh <- compOutcome{resp: resp, err: err}
	}()

	ticker := time.NewTicker(guard.guardInterval)
	defer ticker.Stop()

	for {
		select {
		case res := <-doneCh:
			if ctx.Err() != nil {
				return nil, context.Canceled
			}
			return res.resp, res.err
		case <-ctx.Done():
			cancel()
			<-doneCh
			return nil, context.Canceled
		case <-ticker.C:
			if _, err := guard.check(ctx, "in_flight"); err != nil {
				cancel()
				<-doneCh
				return nil, err
			}
		}
	}
}

func efCompletedIdle(
	ctx context.Context,
	client EngineFitClient,
	guard *efGuard,
	drainTimeout time.Duration,
) (map[string]any, error) {
	if drainTimeout <= 0 {
		drainTimeout = 10 * time.Second
	}
	deadline := time.Now().Add(drainTimeout)
	for {
		if _, err := guard.check(ctx, "draining"); err != nil {
			return nil, err
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, &evidence.PreflightError{Code: "engine_not_idle_after_completion"}
		}
		callCtx, cancel := context.WithTimeout(ctx, rem)
		observed, err := client.Idle(callCtx)
		cancel()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return nil, context.Canceled
			}
			var fte *adapters.FitTransportError
			if errors.As(err, &fte) && fte.Reason == "request_timeout" {
				return nil, &evidence.PreflightError{Code: "engine_not_idle_after_completion"}
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, &evidence.PreflightError{Code: "engine_not_idle_after_completion"}
			}
			return nil, err
		}
		if idleFlag, _ := observed["idle"].(bool); idleFlag {
			return observed, nil
		}
		sleep := min(500*time.Millisecond, time.Until(deadline))
		if sleep <= 0 {
			return nil, &evidence.PreflightError{Code: "engine_not_idle_after_completion"}
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, context.Canceled
		case <-timer.C:
		}
	}
}

func efBuildFitRunDoc(
	session *efSession,
	service map[string]any,
	idle map[string]any,
	initialSample map[string]any,
) map[string]any {
	plan, system := session.plan, session.system
	def := "engine_fit_run.v1"
	if system == "Darwin" {
		def = "engine_fit_run.v2"
	}
	svc := map[string]any{}
	if cleaned, ok := session.redactor.Clean(service).(map[string]any); ok {
		for k, v := range cleaned {
			svc[k] = v
		}
	}
	svc["measurement_source_sha256"] = reporting.ToolSourceSHA256(session.toolVersion)
	svc["idle_before"] = session.redactor.Clean(idle)

	lims := append([]string(nil), efRunBaseLimitations...)
	run := map[string]any{
		"schema_version":                   evidence.SchemaVersion,
		"definition":                       def,
		"run_id":                           efNewUUIDHex(),
		"plan_id":                          plan["plan_id"],
		"engine":                           session.opts.Engine,
		"diagnostic":                       true,
		"performance_comparison_qualified": false,
		"completeness":                     "incomplete",
		"stop_reason":                      nil,
		"binding":                          session.binding,
		"service":                          svc,
		"resources":                        []map[string]any{initialSample},
		"counts":                           map[string]any{},
		"limitations":                      lims,
	}
	planDef := asString(plan["definition"])
	if planDef != "engine_fit_plan.v1" {
		if planDef == "engine_fit_plan.v4" {
			run["definition"] = "engine_fit_run.v5"
		} else {
			run["definition"] = "engine_fit_run.v3"
		}
		run["platform"] = system
		if _, exists := svc["version_missing_reason"]; !exists {
			svc["version_missing_reason"] = nil
		}
	}
	if system == "Windows" {
		run["definition"] = "engine_fit_run.v6"
		filtered := make([]string, 0, len(lims)+4)
		for _, item := range lims {
			if item != "model_binding_is_startup_directory_not_observed_gpu_residency" {
				filtered = append(filtered, item)
			}
		}
		lims = append(filtered, platforms.EngineFitWindowsLimitations()...)
	}
	if asMap(plan["parameters"])["memory_stop_override_reason"] != nil {
		lims = append(lims, "memory_stop_explicitly_disabled")
	}
	if system == "Darwin" {
		lims = append(lims, "process_architecture_and_metal_backend_not_independently_verified")
	}
	run["limitations"] = lims
	return run
}

func efRecordFitFailure(
	err error,
	run map[string]any,
	current map[string]any,
	guard *efGuard,
) int {
	var (
		code   int
		stop   string
		status string
	)
	var fte *adapters.FitTransportError
	var pe *evidence.PreflightError
	switch {
	case errors.Is(err, context.Canceled):
		code, stop, status = 130, "cancelled", "cancelled"
	case errors.As(err, &fte):
		code, stop, status = 3, fte.Reason, "failed"
	case errors.As(err, &pe):
		code, stop, status = 3, pe.Code, "cancelled"
		if current != nil && guard.lastSample != nil {
			stopped := make(map[string]any, len(guard.lastSample))
			for k, v := range guard.lastSample {
				stopped[k] = v
			}
			stopped["phase"] = "stop:" + asString(current["request_id"])
			resources := run["resources"].([]map[string]any)
			run["resources"] = append(resources, stopped)
		}
	default:
		code, stop, status = 4, "evidence_or_io_error", "invalid"
	}
	run["stop_reason"] = stop
	if current != nil && current["reason"] == "request_in_flight" {
		current["status"] = status
		current["reason"] = stop
	}
	return code
}

func efResolveAPIKey(envName string) (*string, error) {
	if envName == "" {
		return nil, nil
	}
	if !efEnvNameRe.MatchString(envName) {
		return nil, &evidence.ContractError{Field: "api_key_env", Reason: "invalid environment variable reference"}
	}
	val, ok := os.LookupEnv(envName)
	if !ok || val == "" || strings.ContainsAny(val, "\r\n") {
		return nil, &evidence.PreflightError{Code: "api_key_environment_unavailable"}
	}
	return &val, nil
}

func efNewUUIDHex() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("runtime: crypto/rand failed: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:])
}

func efPathIsRelativeTo(target, base string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
