package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"inferyard/internal/reporting"
	rt "inferyard/internal/runtime"
)

func printEngineFitPlanUsage() {
	_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard engine-fit plan --model <path> --out <dir> [options]")
	_, _ = fmt.Fprintln(os.Stdout, "  --model <path>                 local model directory or single GGUF (required)")
	_, _ = fmt.Fprintln(os.Stdout, "  --engines <engine...>          diagnostic engines: vllm, llama-cpp, mlx-lm, ollama, polystrata, strata")
	_, _ = fmt.Fprintln(os.Stdout, "  --prompts <path>               optional custom prompts JSON file")
	_, _ = fmt.Fprintln(os.Stdout, "  --max-tokens <int>             max output tokens per request (default 128)")
	_, _ = fmt.Fprintln(os.Stdout, "  --request-timeout <float>      request timeout in seconds (default 60.0)")
	_, _ = fmt.Fprintln(os.Stdout, "  --repetitions <int>            repetitions per prompt (default 1)")
	_, _ = fmt.Fprintln(os.Stdout, "  --min-free-memory-mib <int>    minimum free memory guard in MiB (default 512)")
	_, _ = fmt.Fprintln(os.Stdout, "  --skip-memory-stop <reason>    freeze a reason to disable memory stopping")
	_, _ = fmt.Fprintln(os.Stdout, "  --out <dir>                    new output directory (required)")
}

func splitLongOption(arg string) (string, string, bool) {
	if !strings.HasPrefix(arg, "--") || arg == "--" {
		return "", "", false
	}
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		return arg[:eq], arg[eq+1:], true
	}
	return arg, "", false
}

func runEngineFitPlan(args []string) int {
	const cmd = "engine-fit plan"
	if hasHelpFlag(args) {
		printEngineFitPlanUsage()
		return exitOK
	}

	var (
		modelRaw, outRaw, promptsRaw, skipMemRaw string
		hasModel, hasOut, hasPrompts             bool
		hasMaxTokens, hasTimeout, hasReps        bool
		hasMinMem, hasSkipMem                    bool
		maxTokensVal, repsVal                    int
		timeoutVal                               float64
		minMemVal                                int64
		enginesList                              []string
	)

	takeValue := func(idx int, name string, val string, hasEq bool) (string, int, bool) {
		if hasEq {
			return val, idx, true
		}
		if idx+1 >= len(args) {
			return "", idx, false
		}
		return args[idx+1], idx + 1, true
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return emitArgumentError(cmd, "unexpected positional arguments")
			}
			break
		}
		name, eqVal, hasEq := splitLongOption(arg)
		if name == "" {
			return emitArgumentError(cmd, "unexpected argument: "+arg)
		}
		switch name {
		case "--model":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--model requires a path")
			}
			modelRaw, hasModel, i = v, true, next
		case "--out":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--out requires a directory path")
			}
			outRaw, hasOut, i = v, true, next
		case "--prompts":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--prompts requires a path")
			}
			promptsRaw, hasPrompts, i = v, true, next
		case "--engines":
			var parsed []string
			if hasEq {
				parsed = []string{eqVal}
			} else {
				j := i + 1
				for j < len(args) && args[j] != "--" && !strings.HasPrefix(args[j], "-") {
					parsed = append(parsed, args[j])
					j++
				}
				if len(parsed) == 0 {
					return emitArgumentError(cmd, "--engines requires at least one engine")
				}
				i = j - 1
			}
			for _, eng := range parsed {
				if !validDiagnosticEngines[eng] {
					return emitArgumentError(cmd, fmt.Sprintf("invalid --engines choice %q", eng))
				}
			}
			enginesList = parsed
		case "--max-tokens":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--max-tokens requires an integer")
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				return emitArgumentError(cmd, fmt.Sprintf("invalid --max-tokens value %q", v))
			}
			maxTokensVal, hasMaxTokens, i = n, true, next
		case "--request-timeout":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--request-timeout requires a number")
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return emitArgumentError(cmd, fmt.Sprintf("invalid --request-timeout value %q", v))
			}
			timeoutVal, hasTimeout, i = f, true, next
		case "--repetitions":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--repetitions requires an integer")
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				return emitArgumentError(cmd, fmt.Sprintf("invalid --repetitions value %q", v))
			}
			repsVal, hasReps, i = n, true, next
		case "--min-free-memory-mib":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--min-free-memory-mib requires an integer")
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return emitArgumentError(cmd, fmt.Sprintf("invalid --min-free-memory-mib value %q", v))
			}
			minMemVal, hasMinMem, i = n, true, next
		case "--skip-memory-stop":
			v, next, ok := takeValue(i, name, eqVal, hasEq)
			if !ok {
				return emitArgumentError(cmd, "--skip-memory-stop requires a reason")
			}
			skipMemRaw, hasSkipMem, i = v, true, next
		default:
			return emitArgumentError(cmd, "unrecognized argument: "+arg)
		}
	}

	if !hasModel || !hasOut {
		return emitArgumentError(cmd, "--model and --out are required")
	}
	if hasMinMem && hasSkipMem {
		return emitArgumentError(cmd, "arguments --min-free-memory-mib and --skip-memory-stop are mutually exclusive")
	}

	absModel, err := preserveLinkPath(modelRaw)
	if err != nil {
		return emitExecIOError(cmd)
	}
	absOut, err := preserveLinkPath(outRaw)
	if err != nil {
		return emitExecIOError(cmd)
	}
	absPrompts := ""
	if hasPrompts {
		if absPrompts, err = preserveLinkPath(promptsRaw); err != nil {
			return emitExecIOError(cmd)
		}
	}

	opts := rt.EngineFitPlanOptions{
		ModelPath:   absModel,
		Engines:     enginesList,
		PromptsPath: absPrompts,
		OutDir:      absOut,
	}
	if hasMaxTokens {
		opts.MaxTokens = &maxTokensVal
	}
	if hasTimeout {
		opts.RequestTimeoutSeconds = &timeoutVal
	}
	if hasReps {
		opts.Repetitions = &repsVal
	}
	if hasMinMem {
		opts.MinFreeMemoryMiB = &minMemVal
	}
	if hasSkipMem {
		opts.MemoryStopOverrideReason = &skipMemRaw
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := rt.ExecuteEngineFitPlan(ctx, opts)
	return emitRuntimeResult(cmd, res)
}

func runEngineFitRun(args []string) int {
	const cmd = "engine-fit run"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	planFlag := fs.String("plan", "", "frozen engine-fit plan.json path (required)")
	engineFlag := fs.String("engine", "", "diagnostic engine name (required)")
	endpointURLFlag := fs.String("endpoint-url", "", "loopback service endpoint URL (required)")
	serverPIDFlag := fs.Int("server-pid", 0, "service process ID (required)")
	servedModelFlag := fs.String("served-model", "", "served model identifier (required)")
	apiKeyEnvFlag := fs.String("api-key-env", "", "optional environment variable name holding API key")
	recoveryConfirmFlag := fs.String("recovery-confirm", "", "dirty host-state recovery token")
	recoveryNoteFlag := fs.String("recovery-note", "", "operator recovery confirmation note")
	outFlag := fs.String("out", "", "new output directory (required)")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	if !flagWasSet(fs, "plan") || !flagWasSet(fs, "engine") ||
		!flagWasSet(fs, "endpoint-url") || !flagWasSet(fs, "server-pid") ||
		!flagWasSet(fs, "served-model") || !flagWasSet(fs, "out") {
		return emitArgumentError(
			cmd,
			"--plan, --engine, --endpoint-url, --server-pid, --served-model, and --out are required",
		)
	}
	if !validDiagnosticEngines[*engineFlag] {
		return emitArgumentError(cmd, fmt.Sprintf("invalid --engine choice %q", *engineFlag))
	}
	if code, ok := validateExecEndpointAndPID(cmd, *endpointURLFlag, *serverPIDFlag); !ok {
		return code
	}
	if (*recoveryConfirmFlag != "") != (*recoveryNoteFlag != "") {
		return emitArgumentError(cmd, "recovery confirmation and note must be provided together")
	}

	absPlan, err := preserveLinkPath(*planFlag)
	if err != nil {
		return emitExecIOError(cmd)
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitExecIOError(cmd)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := rt.ExecuteEngineFitRun(ctx, rt.EngineFitRunOptions{
		PlanPath:        absPlan,
		Engine:          *engineFlag,
		EndpointURL:     *endpointURLFlag,
		ServerPID:       *serverPIDFlag,
		ServedModel:     *servedModelFlag,
		APIKeyEnv:       *apiKeyEnvFlag,
		RecoveryConfirm: *recoveryConfirmFlag,
		RecoveryNote:    *recoveryNoteFlag,
		OutDir:          absOut,
		ToolVersion:     cliToolVersion(),
	})
	return emitRuntimeResult(cmd, res)
}

func runEngineFitCompare(args []string) int {
	const cmd = "engine-fit compare"
	if hasHelpFlag(args) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard engine-fit compare --runs <path...> --out <dir>")
		return exitOK
	}

	var (
		runs   []string
		outRaw string
		hasOut bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return emitArgumentError(cmd, "unexpected positional arguments")
			}
			break
		}
		name, eqVal, hasEq := splitLongOption(arg)
		if name == "" {
			return emitArgumentError(cmd, "unexpected argument: "+arg)
		}
		switch name {
		case "--runs":
			if hasEq {
				runs = []string{eqVal}
			} else {
				var parsed []string
				j := i + 1
				for j < len(args) && args[j] != "--" && !strings.HasPrefix(args[j], "-") {
					parsed = append(parsed, args[j])
					j++
				}
				if len(parsed) == 0 {
					return emitArgumentError(cmd, "--runs requires at least one path")
				}
				runs = parsed
				i = j - 1
			}
		case "--out":
			if hasEq {
				outRaw, hasOut = eqVal, true
			} else {
				if i+1 >= len(args) {
					return emitArgumentError(cmd, "--out requires a directory path")
				}
				i++
				outRaw, hasOut = args[i], true
			}
		default:
			return emitArgumentError(cmd, "unrecognized argument: "+arg)
		}
	}
	if len(runs) == 0 || !hasOut {
		return emitArgumentError(cmd, "--runs and --out are required")
	}

	absRuns, err := preserveLinkPaths(runs)
	if err != nil {
		return emitExecIOError(cmd)
	}
	absOut, err := preserveLinkPath(outRaw)
	if err != nil {
		return emitExecIOError(cmd)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	exec := reporting.ExecuteEngineFitCompare(ctx, absRuns, absOut)
	return emitEngineFitReportingResult(cmd, exec)
}
