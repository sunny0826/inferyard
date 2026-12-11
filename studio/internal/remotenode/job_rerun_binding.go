package remotenode

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/preparation"
)

const (
	rerunServiceBindingFile  = "service-binding.json"
	rerunCandidateScratchDir = "_rerun_candidate"
	rerunBindingScratchDir   = "_rerun_binding"
)

func prepareRerunBinding(ctx context.Context, jobDir, fromRun string, ep jobServiceEndpoint) (string, error) {
	if !isExistingDir(fromRun) || ep.URL == "" || ep.ServerPID == nil {
		return "", nil
	}
	ev, err := evidence.LoadTrialEvidence(fromRun, evidence.LoadOptions{Projection: true})
	if err != nil {
		return "", nil
	}
	rawCfg, err := ev.Input("config")
	if err != nil || rawCfg == nil || !config.IsLocalConfig(rawCfg) {
		return "", nil
	}
	rawBundle, err := ev.Input("bundle")
	if err != nil || rawBundle == nil {
		return "", nil
	}
	cfg, err := rewriteRerunLocalConfig(rawCfg, ep)
	if err != nil {
		return "", err
	}
	return bindRerunCandidate(ctx, jobDir, cfg, rawBundle, ep)
}

func rewriteRerunLocalConfig(rawCfg map[string]any, ep jobServiceEndpoint) (map[string]any, error) {
	cfg, err := deepCloneJSONMap(rawCfg)
	if err != nil {
		return nil, err
	}
	epMap, _ := cfg["endpoint"].(map[string]any)
	engMap, _ := cfg["engine"].(map[string]any)
	if epMap == nil || engMap == nil {
		return nil, errors.New("invalid rerun source config")
	}
	oldURL, err := url.Parse(stringField(epMap, "url"))
	if err != nil {
		return nil, err
	}
	newURL, err := url.Parse(ep.URL)
	if err != nil {
		return nil, err
	}
	newPort := newURL.Port()
	if newPort == "" {
		if newURL.Scheme == "https" {
			newPort = "443"
		} else {
			newPort = "80"
		}
	}
	if args, ok := extractStringSlice(engMap["startup_args"]); ok {
		rewritten := replaceExpectedStartupArgs(
			args,
			map[string]string{"--host": newURL.Hostname(), "--port": newPort},
			map[string]string{"--host": oldURL.Hostname()},
		)
		engMap["startup_args"] = stringsToAnySlice(rewritten)
	}
	ticks, err := resolveEndpointStartTicks(ep)
	if err != nil {
		return nil, err
	}
	epMap["url"] = ep.URL
	epMap["server_pid"] = int64(*ep.ServerPID)
	epMap["process_start_ticks"] = ticks
	delete(epMap, "binding_path")
	delete(epMap, "binding_sha256")
	return cfg, nil
}

func resolveEndpointStartTicks(ep jobServiceEndpoint) (int64, error) {
	if ep.ProcessStartTicks != nil {
		return *ep.ProcessStartTicks, nil
	}
	return platforms.ProcessStartTicks(*ep.ServerPID)
}

func bindRerunCandidate(
	ctx context.Context, jobDir string, cfg, bundle map[string]any, ep jobServiceEndpoint,
) (string, error) {
	candDir := filepath.Join(jobDir, rerunCandidateScratchDir)
	bindDir := filepath.Join(jobDir, rerunBindingScratchDir)
	defer func() {
		_ = os.RemoveAll(candDir)
		_ = os.RemoveAll(bindDir)
	}()
	if err := os.MkdirAll(candDir, 0o700); err != nil {
		return "", err
	}
	bundlePath := filepath.Join(candDir, "bundle.json")
	bundleRaw, err := canonicaljson.MarshalCompact(bundle)
	if err != nil {
		return "", err
	}
	if err := evidence.AtomicBytes(bundlePath, bundleRaw); err != nil {
		return "", err
	}
	if bMap, ok := cfg["bundle"].(map[string]any); ok {
		bMap["path"] = bundlePath
	}
	candPath := filepath.Join(candDir, "candidate.json")
	cfgRaw, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		return "", err
	}
	if err := evidence.AtomicBytes(candPath, cfgRaw); err != nil {
		return "", err
	}
	details, err := preparation.BindLocalService(ctx, preparation.BindServiceOptions{
		CandidatePath: candPath,
		PID:           *ep.ServerPID,
		Endpoint:      ep.URL,
		OutDir:        bindDir,
	})
	if err != nil {
		return "", err
	}
	srcBinding := stringField(details, "binding")
	if srcBinding == "" {
		srcBinding = filepath.Join(bindDir, "binding.json")
	}
	rawBinding, err := os.ReadFile(srcBinding)
	if err != nil {
		return "", err
	}
	dstBinding := filepath.Join(jobDir, rerunServiceBindingFile)
	if err := evidence.AtomicBytes(dstBinding, rawBinding); err != nil {
		return "", err
	}
	return dstBinding, nil
}

func replaceExpectedStartupArgs(args []string, replacements, expected map[string]string) []string {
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

func stringsToAnySlice(items []string) []any {
	out := make([]any, len(items))
	for i, s := range items {
		out[i] = s
	}
	return out
}
