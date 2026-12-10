package main

import (
	"context"
	"flag"

	"inferyard/internal/config"
	"inferyard/internal/preparation"
)

func runConfigBind(args []string) int {
	fs := flag.NewFlagSet("config bind", flag.ContinueOnError)
	candidateFlag := fs.String("candidate", "", "unbound candidate.toml path (required)")
	pidFlag := fs.Int("pid", 0, "running service process ID (required)")
	endpointFlag := fs.String("endpoint", "", "loopback service origin URL (required)")
	outFlag := fs.String("out", "", "new output binding directory path (required)")
	if code, ok := parseFlagSet(fs, "config bind", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("config bind", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "candidate") {
		return emitArgumentError("config bind", "--candidate is required")
	}
	if !flagWasSet(fs, "pid") {
		return emitArgumentError("config bind", "--pid is required")
	}
	if !flagWasSet(fs, "endpoint") {
		return emitArgumentError("config bind", "--endpoint is required")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("config bind", "--out is required")
	}
	cfg := provisionedRunConfig{label: "preparation failed", successStatus: "prepared"}
	if err := config.ValidateEndpoint(*endpointFlag); err != nil {
		return handleProvisioningError("config bind", cfg, nil, err)
	}
	if *pidFlag <= 0 {
		return emitArgumentError("config bind", "PID must be positive")
	}
	absCandidate, err := preserveLinkPath(*candidateFlag)
	if err != nil {
		return emitProvisioningIOError("config bind", cfg)
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("config bind", cfg)
	}
	opts := preparation.BindServiceOptions{
		CandidatePath: absCandidate,
		PID:           *pidFlag,
		Endpoint:      *endpointFlag,
		OutDir:        absOut,
	}
	return runProvisioned("config bind", cfg, func(ctx context.Context) (map[string]any, error) {
		return preparation.BindService(ctx, opts)
	})
}
