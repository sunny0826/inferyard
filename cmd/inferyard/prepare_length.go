package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	rt "inferyard/internal/runtime"
)

func runPrepareLength(args []string) int {
	fs := flag.NewFlagSet("prepare-length", flag.ContinueOnError)
	configFlag := fs.String("config", "", "configuration TOML/JSON path (required)")
	specFlag := fs.String("spec", "", "length specification JSON path (required)")
	endpointURLFlag := fs.String("endpoint-url", "", "loopback service endpoint URL override")
	serverPIDFlag := fs.Int("server-pid", 0, "service process ID override")
	outFlag := fs.String("out", "", "new output directory (required)")
	if code, ok := parseFlagSet(fs, "prepare-length", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("prepare-length", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "config") || !flagWasSet(fs, "spec") || !flagWasSet(fs, "out") {
		return emitArgumentError("prepare-length", "--config, --spec, and --out are required")
	}

	hasEndpoint := flagWasSet(fs, "endpoint-url")
	hasPID := flagWasSet(fs, "server-pid")
	if hasEndpoint != hasPID {
		return emitArgumentError("prepare-length", "service binding requires both endpoint and PID")
	}
	if hasEndpoint {
		if code, ok := validateExecEndpointAndPID("prepare-length", *endpointURLFlag, *serverPIDFlag); !ok {
			return code
		}
	}

	var pidPtr *int
	if hasPID {
		v := *serverPIDFlag
		pidPtr = &v
	}

	cfgPath := *configFlag
	if cfgPath != "" {
		resolvedCfg, err := resolveExecPath(cfgPath)
		if err != nil {
			return emitExecIOError("prepare-length")
		}
		cfgPath = resolvedCfg
	}
	specPath := *specFlag
	if specPath != "" {
		resolvedSpec, err := resolveExecPath(specPath)
		if err != nil {
			return emitExecIOError("prepare-length")
		}
		specPath = resolvedSpec
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := rt.ExecutePrepareLength(ctx, rt.PrepareLengthOptions{
		ConfigPath:  cfgPath,
		SpecPath:    specPath,
		OutDir:      *outFlag,
		EndpointURL: *endpointURLFlag,
		ServerPID:   pidPtr,
	})
	return emitRuntimeResult("prepare-length", res)
}
