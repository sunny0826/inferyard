package extensions

import (
	"context"
	"os"
	"path/filepath"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// FreezeExtension freezes an extension spec + config/bundle pair into `<out>/plan.json`,
// matching `inferyard extension freeze --spec <path> --config <path> --out <dir>`.
func FreezeExtension(ctx context.Context, opts FreezeOptions) Result {
	const cmd = "extension freeze"
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return mapErrorToResult(cmd, err)
	}
	resolvedOut, plan, err := freezeExtensionInternal(ctx, opts)
	if err != nil {
		return mapErrorToResult(cmd, err)
	}
	return okResult(cmd, "frozen", resolvedOut, plan)
}

func freezeExtensionInternal(ctx context.Context, opts FreezeOptions) (string, map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if opts.OutDir == "" {
		return "", nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	if info, err := os.Lstat(opts.OutDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", nil, evidence.NewEvidenceError("unsafe_evidence_symlink")
		}
	}
	resolvedSpec, err := evidence.ResolvePath(opts.SpecPath)
	if err != nil {
		return "", nil, err
	}
	resolvedCfg, err := evidence.ResolvePath(opts.ConfigPath)
	if err != nil {
		return "", nil, err
	}
	resolvedOut, err := evidence.ResolvePath(opts.OutDir)
	if err != nil {
		return "", nil, err
	}
	loaded, err := config.LoadConfigWithBundle(resolvedCfg)
	if err != nil {
		return "", nil, err
	}
	specRaw, err := evidence.ReadJSONObject(resolvedSpec)
	if err != nil {
		return "", nil, err
	}
	sourceID := resolveSourceIdentity(opts.SourceIdentity, opts.ToolVersion)
	policy := resolveGuardPolicy(opts.GuardPolicy)
	plan, err := freezeSpec(specRaw, loaded, resolvedOut, sourceID, policy)
	if err != nil {
		return "", nil, err
	}
	return resolvedOut, plan, nil
}

func freezeSpec(
	rawSpec map[string]any,
	loaded *config.LoadedConfig,
	outDir, sourceID string,
	policy map[string]any,
) (map[string]any, error) {
	cfg := deepCopyMap(loaded.Config)
	bundle := deepCopyMap(loaded.Bundle)
	spec := deepCopyMap(rawSpec)

	cfgDig, err := canonicalDigest(cfg)
	if err != nil {
		return nil, err
	}
	bndDig, err := canonicalDigest(bundle)
	if err != nil {
		return nil, err
	}
	defn := asString(spec["definition"])
	if defn == "total_observer_control.v1" || defn == "total_observer_control.v2" {
		polDig, pErr := canonicalDigest(policy)
		if pErr != nil {
			return nil, pErr
		}
		spec["tool_source_sha256"] = sourceID
		spec["config_sha256"] = cfgDig
		spec["bundle_sha256"] = bndDig
		spec["guardian_policy_sha256"] = polDig
	}
	if err := validateExtensionSpec(spec); err != nil {
		return nil, err
	}
	if defn == "total_observer_control.v2" {
		if _, err := readTrialPlan(spec, cfg, bundle); err != nil {
			return nil, err
		}
	}
	if defn != "native_tools.v1" {
		bundleCaseSet := map[string]bool{}
		if bCases, ok := strictMapSlice(bundle["cases"]); ok {
			for _, c := range bCases {
				bundleCaseSet[asString(c["case_id"])] = true
			}
		}
		caseIDs, _ := toStringSlice(spec["case_ids"])
		for _, cid := range caseIDs {
			if !bundleCaseSet[cid] {
				return nil, evidence.NewEvidenceError("extension_case_absent_from_reviewed_bundle")
			}
		}
	}
	plan := map[string]any{
		"kind":               "extension_plan.v1",
		"spec":               spec,
		"config_sha256":      cfgDig,
		"bundle_sha256":      bndDig,
		"tool_source_sha256": sourceID,
	}
	planDig, err := canonicalDigest(plan)
	if err != nil {
		return nil, err
	}
	plan["plan_sha256"] = planDig

	planBytes, err := canonicaljson.MarshalCompact(plan)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(outDir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(outDir, 0o700); err != nil {
		return nil, err
	}
	planTarget, err := evidence.LocalFile(outDir, "plan.json")
	if err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytesWithOverwrite(planTarget, planBytes, false); err != nil {
		return nil, err
	}
	return plan, nil
}

// ReplayExtension replays and seals an offline fixture extension packet into `<out>/<run_id>`,
// matching `inferyard extension replay --packet <path> --out <dir>`.
func ReplayExtension(ctx context.Context, opts ReplayOptions) Result {
	const cmd = "extension replay"
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return mapErrorToResult(cmd, err)
	}
	resolvedPkt, err := evidence.ResolvePath(opts.PacketPath)
	if err != nil {
		return mapErrorToResult(cmd, err)
	}
	packet, err := evidence.ReadJSONObject(resolvedPkt)
	if err != nil {
		return mapErrorToResult(cmd, err)
	}
	if packet["evidence_kind"] != "fixture" {
		return mapErrorToResult(cmd, evidence.NewEvidenceError("offline_import_cannot_grant_live_qualification"))
	}
	sourceID := resolveSourceIdentity(opts.SourceIdentity, opts.ToolVersion)
	packetDir, summary, err := SavePacket(opts.OutDir, packet, "offline_fixture", sourceID)
	if err != nil {
		return mapErrorToResult(cmd, err)
	}
	return okResult(cmd, "software_verified", packetDir, summary)
}
