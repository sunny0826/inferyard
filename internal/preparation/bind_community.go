package preparation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"inferyard/internal/config"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/provisioning"
)

// BindCommunityService binds an existing legacy community service's observed process
// identity into a new output directory (config.toml + preparation.json), matching
// cli/src/inferyard/config/service_binding.py.
func BindCommunityService(ctx context.Context, opts BindServiceOptions) (map[string]any, error) {
	return bindCommunityServiceLoaded(ctx, opts, nil)
}

func bindCommunityServiceLoaded(
	ctx context.Context, opts BindServiceOptions, loaded *config.LoadedConfig,
) (map[string]any, error) {
	if err := bindCheckCtx(ctx); err != nil {
		return nil, err
	}
	if loaded == nil {
		var err error
		loaded, err = bindLoadCandidate(opts.CandidatePath)
		if err != nil {
			return nil, err
		}
	}
	if config.IsLocalConfig(loaded.Config) {
		return nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	if _, err := bindRequirePlatformFn(
		provisioning.PlatformPair{System: "Linux", Arch: "x64"},
		provisioning.PlatformPair{System: "Windows", Arch: "x64"},
		provisioning.PlatformPair{System: "Darwin", Arch: "arm64"},
	); err != nil {
		return nil, err
	}
	outPath, err := bindValidateNewOutPath(opts.OutDir, opts.CandidatePath)
	if err != nil {
		return nil, err
	}
	if err := bindCheckCandidateNotInOut(loaded.Source, outPath); err != nil {
		return nil, err
	}
	if err := engines.ValidateOfflineEndpoint(opts.Endpoint); err != nil {
		return nil, err
	}
	if opts.PID <= 0 {
		return nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}

	cfg := bindDeepCopyMap(loaded.Config)
	engine, engOK := bindAsMap(cfg["engine"])
	endpoint, epOK := bindAsMap(cfg["endpoint"])
	if !engOK || !epOK {
		return nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	startupArgs, argsOK := bindMapToStrings(engine["startup_args"])
	if !argsOK {
		return nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}

	startBefore, err := bindReadCommunityStartTicks(opts.PID)
	if err != nil {
		return nil, err
	}
	snap, err := bindInspectCommunityProcess(opts.PID)
	if err != nil {
		return nil, err
	}
	startAfter, err := bindReadCommunityStartTicks(opts.PID)
	if err != nil {
		return nil, err
	}
	if snap.StartTicks != startBefore || startAfter != startBefore {
		return nil, provisioning.NewPrepError("service_identity_changed", 2, nil)
	}

	host, port, err := bindParseEndpointHostPort(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	if err := engines.MatchLegacyStartupArgs(startupArgs, snap.Argv, host, port); err != nil {
		return nil, bindNormalizeError(err)
	}
	expected := engines.ReplaceStartupArguments(startupArgs, map[string]string{
		"--host": host,
		"--port": strconv.Itoa(port),
	})
	engine["startup_args"] = bindStringsToAny(expected)
	endpoint["url"] = opts.Endpoint
	endpoint["server_pid"] = int64(opts.PID)
	endpoint["process_start_ticks"] = startBefore

	rendered, err := config.RenderTOMLWithComment(cfg, config.BoundTOMLComment)
	if err != nil {
		return nil, provisioning.NewPrepError("serialization_mismatch", 4, nil)
	}
	if err := bindVerifyRenderedTOML(rendered, outPath, cfg); err != nil {
		return nil, err
	}

	createdOut, err := provisioning.OpenOutputDirectory(opts.OutDir, false, nil)
	if err != nil {
		return nil, err
	}
	if createdOut != outPath {
		return nil, provisioning.NewPrepError("output_exists", 2, nil)
	}
	configPath := filepath.Join(createdOut, "config.toml")
	if err := config.WriteVerifiedTOMLWithComment(configPath, cfg, config.BoundTOMLComment); err != nil {
		return nil, bindMapTOMLWriteErr(err)
	}
	if err := bindVerifyWrittenTOML(configPath, cfg); err != nil {
		return nil, err
	}

	prepPath := filepath.Join(createdOut, "preparation.json")
	details := map[string]any{
		"out":                 createdOut,
		"model_requests_sent": int64(0),
		"ready_to_run":        false,
		"config":              configPath,
		"candidate":           loaded.Source,
		"pid":                 int64(opts.PID),
		"start_ticks":         startBefore,
		"endpoint":            opts.Endpoint,
		"preparation":         prepPath,
	}
	return bindFinishOutput(createdOut, bindCommunityOutputKind, details)
}

func bindReadCommunityStartTicks(pid int) (int64, error) {
	ticks, err := bindStartTicksFn(pid)
	if err == nil {
		return ticks, nil
	}
	return 0, bindMapCommunityProcErr(err)
}

func bindInspectCommunityProcess(pid int) (platforms.LiveProcessSnapshot, error) {
	snap, err := bindInspectLiveFn(pid)
	if err == nil {
		return snap, nil
	}
	return platforms.LiveProcessSnapshot{}, bindMapCommunityProcErr(err)
}

func bindMapCommunityProcErr(err error) error {
	var pfe *evidence.PreflightError
	if errors.As(err, &pfe) {
		if pfe.Code == "service_process_unavailable" || pfe.Code == "service_identity_unreadable" {
			return provisioning.NewPrepError(pfe.Code, 2, nil)
		}
		return pfe
	}
	if errors.Is(err, os.ErrNotExist) {
		return provisioning.NewPrepError("service_process_unavailable", 2, nil)
	}
	return provisioning.NewPrepError("service_identity_unreadable", 2, nil)
}
