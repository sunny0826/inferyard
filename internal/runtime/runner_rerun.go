package runtime

import (
	"context"
	"net/url"
	"strings"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func loadRerun(ctx context.Context, opts SingleRunOptions) (*config.LoadedConfig, *analysis.TrialData, map[string]any, error) {
	resolvedRoot, err := evidence.ResolvePath(opts.RerunFrom)
	if err != nil {
		return nil, nil, nil, &evidence.PreflightError{Code: "rerun_requires_sealed_source"}
	}
	reasons, err := evidence.VerifyManifest(resolvedRoot)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, r := range reasons {
		if strings.Contains(r, "manifest_missing") {
			return nil, nil, nil, &evidence.PreflightError{Code: "rerun_requires_sealed_source"}
		}
	}
	parent, err := analysis.ReadTrial(resolvedRoot, analysis.ReadTrialOptions{AllowUnsealed: false})
	if err != nil {
		return nil, nil, nil, err
	}
	cls, err := config.ClassifyVerifiedInputs(parent.Plan, parent.Config, parent.Bundle)
	if err != nil {
		return nil, nil, nil, err
	}
	if cls != "" {
		return nil, nil, nil, &evidence.PreflightError{Code: "context_speed_requires_new_plan_and_batch"}
	}
	if asString(parent.Run["execution_mode"]) != "single" || asString(parent.Run["kind"]) != "run" {
		return nil, nil, nil, &evidence.PreflightError{Code: "rerun_requires_single_run_source"}
	}
	if opts.EndpointURL == "" || opts.ServerPID == nil {
		return nil, nil, nil, &evidence.PreflightError{Code: "service_binding_requires_endpoint_and_pid"}
	}
	ticksFn := opts.ProcessStartTicksFn
	if ticksFn == nil {
		ticksFn = platforms.ProcessStartTicks
	}
	newStart, err := mapProcessStartTicks(ticksFn, *opts.ServerPID)
	if err != nil {
		return nil, nil, nil, err
	}
	cfg := compactCopyMap(parent.Config)
	bundle := compactCopyMap(parent.Bundle)
	ep := asMap(cfg["endpoint"])
	oldURL, err := url.Parse(asString(ep["url"]))
	if err != nil {
		return nil, nil, nil, &evidence.PreflightError{Code: "invalid_endpoint_url"}
	}
	newURL, err := url.Parse(opts.EndpointURL)
	if err != nil || newURL.Hostname() == "" {
		return nil, nil, nil, &evidence.PreflightError{Code: "invalid_endpoint_url"}
	}
	newPort := newURL.Port()
	if newPort == "" {
		if newURL.Scheme == "https" {
			newPort = "443"
		} else {
			newPort = "80"
		}
	}
	if eng := asMap(cfg["engine"]); eng != nil {
		replaced := replaceStartupArgsExpected(
			toStringSlice(eng["startup_args"]),
			map[string]string{"--host": newURL.Hostname(), "--port": newPort},
			map[string]string{"--host": oldURL.Hostname()},
		)
		anyArgs := make([]any, len(replaced))
		for i, a := range replaced {
			anyArgs[i] = a
		}
		eng["startup_args"] = anyArgs
	}
	ep["url"] = opts.EndpointURL
	ep["server_pid"] = int64(*opts.ServerPID)
	ep["process_start_ticks"] = newStart
	if evidence.IsLocalConfig(cfg) {
		if opts.ServiceBinding == "" {
			return nil, nil, nil, &evidence.PreflightError{Code: "local_engine_service_binding_required"}
		}
		if err := ApplyLocalBinding(ctx, cfg, opts.ServiceBinding); err != nil {
			return nil, nil, nil, err
		}
	}
	parentObs, err := RequireTransition(opts.RerunFrom, cfg, PreflightResult{ProcessStartTicksFn: ticksFn})
	if err != nil {
		return nil, nil, nil, err
	}
	if opts.OutputRoot != "" {
		resolvedOut, rErr := evidence.ResolvePath(opts.OutputRoot)
		if rErr != nil {
			return nil, nil, nil, rErr
		}
		asMap(cfg["output"])["root"] = resolvedOut
	}
	if opts.APIKeyEnv != "" {
		ep["api_key_env"] = opts.APIKeyEnv
	}
	if err := config.ValidateRuntimeConfig(cfg); err != nil {
		return nil, nil, nil, err
	}
	origSrc, err := parent.Evidence.ConfigurationSource()
	if err != nil {
		return nil, nil, nil, err
	}
	loaded := &config.LoadedConfig{
		Config:              cfg,
		Bundle:              bundle,
		SourceData:          origSrc.Data,
		SourceMediaType:     origSrc.MediaType,
		SourceMissingReason: origSrc.MissingReason,
	}
	return loaded, parent, parentObs, nil
}

func replaceStartupArgsExpected(args []string, replacements, expected map[string]string) []string {
	result := append([]string(nil), args...)
	for i, arg := range args {
		opt, inline, hasEq := strings.Cut(arg, "=")
		rep, ok := replacements[opt]
		if !ok {
			continue
		}
		var cur string
		hasVal := false
		if hasEq {
			cur, hasVal = inline, true
		} else if i+1 < len(args) {
			cur, hasVal = args[i+1], true
		}
		if !hasVal {
			continue
		}
		if exp, hasExp := expected[opt]; hasExp && cur != exp {
			continue
		}
		if hasEq {
			result[i] = opt + "=" + rep
		} else {
			result[i+1] = rep
		}
	}
	return result
}
