package preparation

import (
	"context"
	"os"
	"path/filepath"

	"inferyard/internal/config"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

func candBinaryRuntimeRoots(exePath, resolvedExe string) []string {
	parent, _ := splitRawParentBase(resolvedExe)
	roots := []string{parent}
	grandParent, baseName := splitRawParentBase(parent)
	if isSymlinkPath(exePath) && baseName == "bin" {
		siblingLib := evidence.JoinRaw(grandParent, "lib")
		if isDir(siblingLib) && !isSymlinkPath(siblingLib) {
			if libRes, err := evidence.ResolvePathStrict(siblingLib); err == nil && libRes != parent {
				roots = append(roots, libRes)
			}
		}
	}
	return roots
}

func candBuildLlamaCppInstallation(exePath string) (map[string]any, error) {
	if exePath == "" {
		return nil, &evidence.PreflightError{Code: "local_engine_locator_missing"}
	}
	if !filepath.IsAbs(exePath) {
		return nil, &evidence.PreflightError{Code: "local_engine_absolute_path_required"}
	}
	if _, err := os.Stat(exePath); err != nil {
		return nil, &evidence.PreflightError{Code: "local_engine_locator_missing"}
	}
	if !isRegularFile(exePath) {
		return nil, &evidence.PreflightError{Code: "local_engine_executable_invalid"}
	}
	parentRaw, _ := splitRawParentBase(exePath)
	cwdResolved, err := evidence.ResolvePathStrict(parentRaw)
	if err != nil || !isDir(cwdResolved) {
		return nil, &evidence.PreflightError{Code: "local_engine_cwd_invalid"}
	}
	resolvedExe, err := evidence.ResolvePathStrict(exePath)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "local_engine_locator_missing"}
	}
	roots := candBinaryRuntimeRoots(exePath, resolvedExe)
	rootsAny := make([]any, len(roots))
	for i, r := range roots {
		rootsAny[i] = r
	}
	payload := map[string]any{
		"schema_version":    int64(SchemaVersion),
		"definition":        "local-engine-installation.v1",
		"family":            "llama-cpp",
		"executable":        filepath.Clean(exePath),
		"working_directory": cwdResolved,
		"runtime_roots":     rootsAny,
		"environment":       map[string]any{},
	}
	return config.ValidateInstallationDeclaration(payload)
}

func candResolveEngineSource(ctx context.Context, opts CreateCandidateOptions) (map[string]any, map[string]any, string, string, error) {
	switch {
	case opts.Installation != "":
		instFile := opts.Installation
		if isDir(instFile) {
			instFile = evidence.JoinRaw(instFile, "installation.json")
		}
		inst, err := engines.ReadInstallation(instFile)
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		rt, _, err := config.FreezeInstallation(ctx, inst)
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		return inst, rt, "", instFile, nil
	case opts.RuntimeReceipt != "":
		prof, exePath, _, err := candVerifyReceipt(opts.RuntimeReceipt, "")
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		inst, err := candBuildLlamaCppInstallation(exePath)
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		rt, _, err := config.FreezeInstallation(ctx, inst)
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		return inst, rt, prof.mode, opts.RuntimeReceipt, nil
	case opts.Engine != "":
		exePath, err := evidence.ResolvePathStrict(opts.Engine)
		if err != nil {
			return nil, nil, "", "", provisioning.NewPrepError("local_engine_locator_missing", 2, nil)
		}
		inst, err := candBuildLlamaCppInstallation(exePath)
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		rt, _, err := config.FreezeInstallation(ctx, inst)
		if err != nil {
			return nil, nil, "", "", wrapPrepError(err)
		}
		return inst, rt, "", exePath, nil
	default:
		return nil, nil, "", "", provisioning.NewPrepError("invalid_input", 2, nil)
	}
}

func candRequestedTargetPairs(opts CreateCandidateOptions) ([][2]string, error) {
	bundlesList := opts.Bundles
	if len(bundlesList) == 0 && opts.Bundle != "" {
		bundlesList = []string{opts.Bundle}
	}
	outsList := opts.Outs
	if len(outsList) == 0 && opts.Out != "" {
		outsList = []string{opts.Out}
	}
	if len(bundlesList) == 0 || len(bundlesList) != len(outsList) {
		return nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	pairs := make([][2]string, len(bundlesList))
	for i := range bundlesList {
		if bundlesList[i] == "" || outsList[i] == "" {
			return nil, provisioning.NewPrepError("invalid_input", 2, nil)
		}
		pairs[i] = [2]string{bundlesList[i], outsList[i]}
	}
	return pairs, nil
}

func candResolveBundleTarget(rawBundle, rawOut, engineLocator, modelInput string) (string, candBundleTarget, error) {
	_, statErr := os.Stat(rawBundle)
	if !filepath.IsAbs(rawBundle) && statErr != nil {
		regName, rawBytes, doc, err := candResolveRegisteredBundle(rawBundle)
		if err != nil {
			return "", candBundleTarget{}, err
		}
		out, err := candValidateNewPath(rawOut, []string{engineLocator, modelInput})
		if err != nil {
			return "", candBundleTarget{}, err
		}
		resolvedBundle := filepath.Join(out, strVal(doc["bundle_id"])+".json")
		return "registered:" + regName, candBundleTarget{
			resolvedPath: resolvedBundle,
			bundle:       doc,
			out:          out,
			rawOut:       rawOut,
			bundleRaw:    rawBytes,
		}, nil
	}
	out, err := candValidateNewPath(rawOut, []string{engineLocator, modelInput, rawBundle})
	if err != nil {
		return "", candBundleTarget{}, err
	}
	provisioning.SyncWorkspaceBundlePath(rawBundle)
	resolvedBundle, err := evidence.ResolvePathStrict(rawBundle)
	if err != nil {
		return "", candBundleTarget{}, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	doc, err := candLoadLocalBundle(resolvedBundle)
	if err != nil {
		return "", candBundleTarget{}, err
	}
	return resolvedBundle, candBundleTarget{
		resolvedPath: resolvedBundle,
		bundle:       doc,
		out:          out,
		rawOut:       rawOut,
		bundleSrc:    rawBundle,
	}, nil
}

func candExtractBundleTargets(opts CreateCandidateOptions, engineLocator, modelInput, results string) ([]candBundleTarget, error) {
	pairs, err := candRequestedTargetPairs(opts)
	if err != nil {
		return nil, err
	}
	resolvedOuts := map[string]bool{}
	seenBundles := map[string]bool{}
	targets := make([]candBundleTarget, 0, len(pairs))
	for _, pair := range pairs {
		bundleKey, target, err := candResolveBundleTarget(pair[0], pair[1], engineLocator, modelInput)
		if err != nil {
			return nil, err
		}
		if resolvedOuts[target.out] {
			return nil, provisioning.NewPrepError("output_exists", 2, nil)
		}
		if isRelativeTo(results, target.out) || seenBundles[bundleKey] {
			return nil, provisioning.NewPrepError("invalid_input", 2, nil)
		}
		resolvedOuts[target.out] = true
		seenBundles[bundleKey] = true
		targets = append(targets, target)
	}
	return targets, nil
}
