package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
	rt "inferyard/internal/runtime"
)

// resolveExecPath mirrors Python cli/request.py Path(raw).resolve() without
// trimming whitespace and resolving symlinks left-to-right before applying "..".
func resolveExecPath(raw string) (string, error) {
	return evidence.ResolvePath(raw)
}

func emitExecIOError(cmd string) int {
	_, _ = fmt.Fprintln(os.Stderr, "local input/output error; check file accessibility")
	return emitResult(exitError, commandResult{
		Command:      cmd,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"io_error"},
		Details:      nil,
	})
}

func emitRuntimeResult(cmd string, res rt.RunResult) int {
	if res.Stderr != "" {
		_, _ = fmt.Fprint(os.Stderr, res.Stderr)
	}
	var det any
	if len(res.Details) > 0 {
		det = res.Details
	}
	return emitResult(res.ExitCode, commandResult{
		Command:      cmd,
		Status:       res.Status,
		Completeness: res.Completeness,
		RunID:        res.RunID,
		EvidenceDir:  res.EvidenceDir,
		Limitations:  res.Limitations,
		Details:      det,
	})
}

func validateExecEndpointAndPID(cmd, endpointURL string, pid int) (int, bool) {
	if err := config.ValidateEndpoint(endpointURL); err != nil {
		return handleExecutionError(cmd, err), false
	}
	if pid <= 0 {
		return emitBlocked(cmd, "endpoint.server_pid", "must be positive"), false
	}
	return exitOK, true
}

func runProbe(args []string) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	configFlag := fs.String("config", "", "configuration TOML/JSON path (required)")
	recoveryConfirmFlag := fs.String("recovery-confirm", "", "dirty host-state recovery token")
	recoveryNoteFlag := fs.String("recovery-note", "", "operator recovery confirmation note")
	if code, ok := parseFlagSet(fs, "probe", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("probe", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "config") {
		return emitArgumentError("probe", "--config is required")
	}
	if (*recoveryConfirmFlag != "") != (*recoveryNoteFlag != "") {
		return emitArgumentError("probe", "recovery confirmation and note must be provided together")
	}
	resolvedCfg, err := resolveExecPath(*configFlag)
	if err != nil {
		return emitExecIOError("probe")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := rt.ExecuteProbe(ctx, rt.SingleRunOptions{
		ConfigPath:    resolvedCfg,
		RecoveryToken: *recoveryConfirmFlag,
		RecoveryNote:  *recoveryNoteFlag,
		LiveEvents:    evidence.NewLiveEventEmitter(nil),
	})
	return emitRuntimeResult("probe", res)
}

func runExec(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	configFlag := fs.String("config", "", "single-service configuration TOML/JSON path")
	rerunFromFlag := fs.String("rerun-from", "", "sealed single run directory to rerun on a fresh service")
	planFlag := fs.String("plan", "", "frozen plan directory or plan.json path")
	diagnosticFlag := fs.Bool("diagnostic", false, "mark run as diagnostic (non-formal)")
	outputRootFlag := fs.String("output-root", "", "output root directory (required with --plan; optional with --rerun-from)")
	workloadFlag := fs.String("workload", "", "next workload ID for explicit service handoff")
	handoffNoteFlag := fs.String("handoff-note", "", "operator handoff note for workload transition")
	serviceBindingFlag := fs.String("service-binding", "", "bound local-engine-binding.v1 JSON path")
	endpointURLFlag := fs.String("endpoint-url", "", "loopback service endpoint URL override")
	serverPIDFlag := fs.Int("server-pid", 0, "service process ID override")
	apiKeyEnvFlag := fs.String("api-key-env", "", "environment variable name holding optional bearer API key")
	recoveryConfirmFlag := fs.String("recovery-confirm", "", "dirty host-state recovery token")
	recoveryNoteFlag := fs.String("recovery-note", "", "operator recovery confirmation note")
	if code, ok := parseFlagSet(fs, "run", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("run", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "run", boolFlagCheck{"diagnostic", diagnosticFlag}); !ok {
		return code
	}

	hasCfg := flagWasSet(fs, "config")
	hasRerun := flagWasSet(fs, "rerun-from")
	hasPlan := flagWasSet(fs, "plan")
	originCount := 0
	for _, set := range []bool{hasCfg, hasRerun, hasPlan} {
		if set {
			originCount++
		}
	}
	if originCount == 0 {
		return emitArgumentError("run", "one of the arguments --config --rerun-from --plan is required")
	}
	if originCount > 1 {
		return emitArgumentError("run", "arguments --config, --rerun-from, and --plan are mutually exclusive")
	}

	hasOutRoot := flagWasSet(fs, "output-root")
	hasBinding := flagWasSet(fs, "service-binding")
	hasEndpoint := flagWasSet(fs, "endpoint-url")
	hasPID := flagWasSet(fs, "server-pid")
	hasAPIKey := flagWasSet(fs, "api-key-env")

	if hasPlan && !hasOutRoot {
		return emitArgumentError("run", "--plan requires --output-root")
	}
	if (*workloadFlag != "" || *handoffNoteFlag != "") && !hasPlan {
		return emitArgumentError("run", "workload and handoff options require experiment execution")
	}
	if hasBinding && (!(hasPlan || hasRerun) || !hasEndpoint || !hasPID) {
		return emitArgumentError("run", "--service-binding requires an explicit rerun or experiment binding")
	}
	if (hasEndpoint || hasPID || hasOutRoot || hasAPIKey) && !(hasRerun || hasPlan) {
		return emitArgumentError("run", "endpoint/PID overrides require rerun or experiment execution")
	}
	if hasRerun {
		if !(hasEndpoint && hasPID) {
			return emitArgumentError("run", "rerun requires --endpoint-url and --server-pid")
		}
		if code, ok := validateExecEndpointAndPID("run", *endpointURLFlag, *serverPIDFlag); !ok {
			return code
		}
	}
	if hasPlan {
		if hasEndpoint != hasPID {
			return emitArgumentError("run", "service binding requires both endpoint and PID")
		}
		if hasEndpoint {
			if code, ok := validateExecEndpointAndPID("run", *endpointURLFlag, *serverPIDFlag); !ok {
				return code
			}
		}
	}
	if (*recoveryConfirmFlag != "") != (*recoveryNoteFlag != "") {
		return emitArgumentError("run", "recovery confirmation and note must be provided together")
	}

	var (
		resolvedCfg, resolvedRerun, resolvedPlan, resolvedOutRoot, resolvedBinding string
		err                                                                        error
	)
	if hasCfg {
		if resolvedCfg, err = resolveExecPath(*configFlag); err != nil {
			return emitExecIOError("run")
		}
	}
	if hasRerun {
		if resolvedRerun, err = resolveExecPath(*rerunFromFlag); err != nil {
			return emitExecIOError("run")
		}
	}
	if hasPlan {
		if resolvedPlan, err = resolveExecPath(*planFlag); err != nil {
			return emitExecIOError("run")
		}
	}
	if hasOutRoot {
		if resolvedOutRoot, err = resolveExecPath(*outputRootFlag); err != nil {
			return emitExecIOError("run")
		}
	}
	if hasBinding {
		if resolvedBinding, err = resolveExecPath(*serviceBindingFlag); err != nil {
			return emitExecIOError("run")
		}
	}

	var pidPtr *int
	if hasPID {
		v := *serverPIDFlag
		pidPtr = &v
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	emitter := evidence.NewLiveEventEmitter(nil)

	if hasPlan {
		res := rt.ExecuteBatchRun(ctx, rt.BatchRunOptions{
			PlanDir:        resolvedPlan,
			OutputRoot:     resolvedOutRoot,
			Workload:       *workloadFlag,
			EndpointURL:    *endpointURLFlag,
			ServerPID:      pidPtr,
			APIKeyEnv:      *apiKeyEnvFlag,
			ServiceBinding: resolvedBinding,
			HandoffNote:    *handoffNoteFlag,
			Diagnostic:     *diagnosticFlag,
			RecoveryToken:  *recoveryConfirmFlag,
			RecoveryNote:   *recoveryNoteFlag,
			LiveEvents:     emitter,
			Stderr:         os.Stderr,
		})
		return emitRuntimeResult("run", res)
	}
	res := rt.ExecuteSingleRun(ctx, rt.SingleRunOptions{
		ConfigPath:     resolvedCfg,
		RerunFrom:      resolvedRerun,
		OutputRoot:     resolvedOutRoot,
		Diagnostic:     *diagnosticFlag,
		EndpointURL:    *endpointURLFlag,
		ServerPID:      pidPtr,
		APIKeyEnv:      *apiKeyEnvFlag,
		ServiceBinding: resolvedBinding,
		HandoffNote:    *handoffNoteFlag,
		RecoveryToken:  *recoveryConfirmFlag,
		RecoveryNote:   *recoveryNoteFlag,
		LiveEvents:     emitter,
	})
	return emitRuntimeResult("run", res)
}

func runResume(args []string) int {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	fromRunFlag := fs.String("from-run", "", "unfinished batch trial run directory to resume (required)")
	workloadFlag := fs.String("workload", "", "workload ID confirmation for resumed trial")
	handoffNoteFlag := fs.String("handoff-note", "", "operator handoff note for replaced service")
	serviceBindingFlag := fs.String("service-binding", "", "bound local-engine-binding.v1 JSON path")
	endpointURLFlag := fs.String("endpoint-url", "", "loopback service endpoint URL override")
	serverPIDFlag := fs.Int("server-pid", 0, "service process ID override")
	apiKeyEnvFlag := fs.String("api-key-env", "", "environment variable name holding optional bearer API key")
	recoveryConfirmFlag := fs.String("recovery-confirm", "", "dirty host-state recovery token")
	recoveryNoteFlag := fs.String("recovery-note", "", "operator recovery confirmation note")
	if code, ok := parseFlagSet(fs, "resume", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("resume", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "from-run") {
		return emitArgumentError("resume", "--from-run is required")
	}

	hasBinding := flagWasSet(fs, "service-binding")
	hasEndpoint := flagWasSet(fs, "endpoint-url")
	hasPID := flagWasSet(fs, "server-pid")

	if hasBinding && (!hasEndpoint || !hasPID) {
		return emitArgumentError("resume", "--service-binding requires an explicit rerun or experiment binding")
	}
	if hasEndpoint != hasPID {
		return emitArgumentError("resume", "service binding requires both endpoint and PID")
	}
	if hasEndpoint {
		if code, ok := validateExecEndpointAndPID("resume", *endpointURLFlag, *serverPIDFlag); !ok {
			return code
		}
	}
	if (*recoveryConfirmFlag != "") != (*recoveryNoteFlag != "") {
		return emitArgumentError("resume", "recovery confirmation and note must be provided together")
	}

	resolvedFromRun, err := resolveExecPath(*fromRunFlag)
	if err != nil {
		return emitExecIOError("resume")
	}
	resolvedBinding := ""
	if hasBinding {
		if resolvedBinding, err = resolveExecPath(*serviceBindingFlag); err != nil {
			return emitExecIOError("resume")
		}
	}

	var pidPtr *int
	if hasPID {
		v := *serverPIDFlag
		pidPtr = &v
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := rt.ExecuteBatchRun(ctx, rt.BatchRunOptions{
		ResumeFrom:     resolvedFromRun,
		Workload:       *workloadFlag,
		EndpointURL:    *endpointURLFlag,
		ServerPID:      pidPtr,
		APIKeyEnv:      *apiKeyEnvFlag,
		ServiceBinding: resolvedBinding,
		HandoffNote:    *handoffNoteFlag,
		RecoveryToken:  *recoveryConfirmFlag,
		RecoveryNote:   *recoveryNoteFlag,
		LiveEvents:     evidence.NewLiveEventEmitter(nil),
		Stderr:         os.Stderr,
	})
	return emitRuntimeResult("resume", res)
}
