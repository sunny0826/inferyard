package main

import (
	"context"
	"flag"

	"inferyard/internal/provisioning"
)

var validManagedVenvFamilies = map[string]bool{
	"mlx-lm": true,
	"vllm":   true,
	"omlx":   true,
}

func runEngineAcquire(args []string) int {
	fs := flag.NewFlagSet("engine acquire", flag.ContinueOnError)
	sourceFlag := fs.String("source", "", "pinned HTTPS engine archive or binary URL (required)")
	outFlag := fs.String("out", "", "new output directory path (required)")
	proxyFlag := fs.String("proxy-origin", "", "explicit http(s) proxy origin (scheme://host[:port])")
	resumeFlag := fs.Bool("resume", false, "resume an incomplete .part download when present")
	progressFlag := fs.Bool("progress-stream", false, "emit single-line JSON transfer progress events on stderr")
	timeoutFlag := fs.Float64("timeout-seconds", 1800, "positive finite seconds per network operation (default: 1800)")
	if code, ok := parseFlagSet(fs, "engine acquire", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("engine acquire", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "engine acquire",
		boolFlagCheck{"resume", resumeFlag},
		boolFlagCheck{"progress-stream", progressFlag},
	); !ok {
		return code
	}
	if !flagWasSet(fs, "source") {
		return emitArgumentError("engine acquire", "--source is required")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("engine acquire", "--out is required")
	}
	cfg := provisionedRunConfig{
		label: "engine acquisition failed", successStatus: "prepared", includeCause: true,
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("engine acquire", cfg)
	}
	return runProvisioned("engine acquire", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.AcquireEngine(ctx, provisioning.EngineAcquireOptions{
			Source:      *sourceFlag,
			OutDir:      absOut,
			ProxyOrigin: explicitFlagString(fs, "proxy-origin", *proxyFlag),
			Resume:      *resumeFlag,
			Timeout:     parseTransferTimeout(*timeoutFlag),
			Emitter:     progressEmitterIfEnabled(*progressFlag),
		})
	})
}

func runEnginePrepare(args []string) int {
	fs := flag.NewFlagSet("engine prepare", flag.ContinueOnError)
	sourceFlag := fs.String("source", "", "pinned HTTPS engine archive or binary URL (required)")
	outFlag := fs.String("out", "", "new output directory path (required)")
	shaFlag := fs.String("expected-sha256", "", "optional lowercase 64-hex SHA-256 digest")
	profileFlag := fs.String("profile", "", "optional pinned Windows runtime profile name")
	var runtimeSources stringSliceFlag
	var runtimeSHAs stringSliceFlag
	fs.Var(&runtimeSources, "runtime-source", "optional companion runtime archive URL (repeatable)")
	fs.Var(&runtimeSHAs, "runtime-expected-sha256", "optional SHA-256 for --runtime-source (repeatable)")
	proxyFlag := fs.String("proxy-origin", "", "explicit http(s) proxy origin (scheme://host[:port])")
	resumeFlag := fs.Bool("resume", false, "resume an incomplete .part download when present")
	progressFlag := fs.Bool("progress-stream", false, "emit single-line JSON transfer progress events on stderr")
	timeoutFlag := fs.Float64("timeout-seconds", 1800, "positive finite seconds per network operation (default: 1800)")
	if code, ok := parseFlagSet(fs, "engine prepare", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("engine prepare", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "engine prepare",
		boolFlagCheck{"resume", resumeFlag},
		boolFlagCheck{"progress-stream", progressFlag},
	); !ok {
		return code
	}
	if !flagWasSet(fs, "source") {
		return emitArgumentError("engine prepare", "--source is required")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("engine prepare", "--out is required")
	}
	cfg := provisionedRunConfig{
		label: "engine preparation failed", successStatus: "prepared", includeCause: true,
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("engine prepare", cfg)
	}
	cleanedSHAs := make([]string, len(runtimeSHAs))
	for i, s := range runtimeSHAs {
		if s == "" {
			cleanedSHAs[i] = " "
		} else {
			cleanedSHAs[i] = s
		}
	}
	return runProvisioned("engine prepare", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.PrepareEngine(ctx, provisioning.EnginePrepareOptions{
			Source:                *sourceFlag,
			OutDir:                absOut,
			ExpectedSHA256:        explicitFlagString(fs, "expected-sha256", *shaFlag),
			Profile:               explicitFlagString(fs, "profile", *profileFlag),
			RuntimeURLs:           []string(runtimeSources),
			RuntimeExpectedSHA256: cleanedSHAs,
			ProxyOrigin:           explicitFlagString(fs, "proxy-origin", *proxyFlag),
			Resume:                *resumeFlag,
			Timeout:               parseTransferTimeout(*timeoutFlag),
			Emitter:               progressEmitterIfEnabled(*progressFlag),
		})
	})
}

func runEnginePrepareVenv(args []string) int {
	fs := flag.NewFlagSet("engine prepare-venv", flag.ContinueOnError)
	familyFlag := fs.String("family", "", "managed venv engine family: mlx-lm | vllm | omlx (required)")
	outFlag := fs.String("out", "", "managed venv output directory path (required)")
	var packages stringSliceFlag
	var wheelURLs stringSliceFlag
	fs.Var(&packages, "package", "package requirement passed to uv pip install (repeatable)")
	fs.Var(&wheelURLs, "wheel-url", "wheel URL or local wheel path passed to uv pip install (repeatable)")
	pythonFlag := fs.String("python", "3.12", "Python version or interpreter passed to uv venv (default: 3.12)")
	versionFlag := fs.String("version", "", "optional explicit version fallback recorded in the managed engine receipt")
	releaseIDFlag := fs.String("release-id", "", "optional catalog release identifier recorded in the managed engine receipt")
	buildIDFlag := fs.String("build-id", "", "optional catalog build identifier recorded in the managed engine receipt")
	upgradeFlag := fs.Bool("upgrade", false, "upgrade an existing managed venv engine directory in place")
	proxyFlag := fs.String("proxy-origin", "", "explicit http(s) proxy origin (scheme://host[:port])")
	progressFlag := fs.Bool("progress-stream", false, "emit single-line JSON installation progress events on stderr")
	if code, ok := parseFlagSet(fs, "engine prepare-venv", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("engine prepare-venv", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "engine prepare-venv",
		boolFlagCheck{"upgrade", upgradeFlag},
		boolFlagCheck{"progress-stream", progressFlag},
	); !ok {
		return code
	}
	if !flagWasSet(fs, "family") {
		return emitArgumentError("engine prepare-venv", "--family is required")
	}
	if !validManagedVenvFamilies[*familyFlag] {
		return emitArgumentError("engine prepare-venv", "invalid --family: "+*familyFlag)
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("engine prepare-venv", "--out is required")
	}
	cfg := provisionedRunConfig{
		label: "engine venv preparation failed", successStatus: "prepared",
		includeCause: true, catchOSError: true,
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("engine prepare-venv", cfg)
	}
	return runProvisioned("engine prepare-venv", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.PrepareManagedVenv(ctx, provisioning.ManagedVenvOptions{
			OutDir:      absOut,
			Family:      *familyFlag,
			Packages:    []string(packages),
			WheelURLs:   []string(wheelURLs),
			Python:      *pythonFlag,
			Version:     *versionFlag,
			ReleaseID:   *releaseIDFlag,
			BuildID:     *buildIDFlag,
			ProxyOrigin: *proxyFlag,
			Upgrade:     *upgradeFlag,
			Emitter:     progressEmitterIfEnabled(*progressFlag),
		})
	})
}
