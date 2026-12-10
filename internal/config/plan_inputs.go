package config

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// NormalizedConfig mirrors config/plan_inputs.py:normalized_config.
func NormalizedConfig(raw []byte, filename, sourceDirectory, bundlePath string) (map[string]any, error) {
	isTOML := strings.HasSuffix(filename, ".toml")
	var incoming map[string]any
	var err error
	if isTOML {
		incoming, err = ParseTOML(raw, "plan.config", "invalid source encoding or TOML")
	} else {
		incoming, err = ParseJSONObject(raw, "plan.config")
	}
	if err != nil {
		return nil, err
	}
	cfg, err := normalizeConfigDict(incoming, sourceDirectory, isTOML, true)
	if err != nil {
		return nil, err
	}
	bnd, _ := asMap(cfg["bundle"])
	bnd["path"] = bundlePath
	return cfg, nil
}

// RuntimeSnapshot mirrors config/plan_inputs.py:runtime_snapshot.
func RuntimeSnapshot(workload map[string]any, raw []byte, sourceDirectory string) (map[string]any, []byte, error) {
	cfgRef, _ := asMap(workload["config"])
	bndRef, _ := asMap(workload["bundle"])
	cfg, err := NormalizedConfig(raw, stringVal(cfgRef["path"]), sourceDirectory, stringVal(bndRef["path"]))
	if err != nil {
		return nil, nil, err
	}
	content, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		return nil, nil, err
	}
	digest := evidence.SHA256Bytes(content)
	binding := map[string]any{
		"workload_id":      workload["workload_id"],
		"source_directory": sourceDirectory,
		"config": map[string]any{
			"path":   "runtime-configs/" + digest + ".json",
			"sha256": digest,
		},
	}
	return binding, content, nil
}

// SourceBytes mirrors config/plan_inputs.py:source_bytes.
func SourceBytes(root string, ref map[string]any) (string, []byte, error) {
	rel := stringVal(ref["path"])
	fullPath := filepath.Join(root, filepath.FromSlash(rel))
	resolvedPath, err := resolvePath(fullPath)
	if err != nil {
		return "", nil, evidence.NewEvidenceError("plan_reference_escapes_input_directory")
	}
	resolvedRoot, err := resolvePath(root)
	if err != nil {
		return "", nil, evidence.NewEvidenceError("plan_reference_escapes_input_directory")
	}
	if !isWithinRoot(resolvedPath, resolvedRoot) {
		return "", nil, evidence.NewEvidenceError("plan_reference_escapes_input_directory")
	}
	raw, err := ReadDocument(fullPath)
	if err != nil {
		return "", nil, err
	}
	if evidence.SHA256Bytes(raw) != stringVal(ref["sha256"]) {
		return "", nil, evidence.NewEvidenceError("plan_source_hash_mismatch")
	}
	return fullPath, raw, nil
}

// ValidateWorkloadInputs mirrors config/plan_inputs.py:validate_workload_inputs.
func ValidateWorkloadInputs(workload, cfg, bundle map[string]any, expProfile string) error {
	if _, err := ClassifyWorkloadInputs(workload, cfg, bundle, expProfile); err != nil {
		return err
	}
	eng, _ := asMap(cfg["engine"])
	proto, _ := asMap(workload["protocol"])
	if isLabAdapter(stringVal(eng["adapter"])) && (workload["purpose"] != "quality" || proto["kind"] != "fixed") {
		return &evidence.ContractError{Field: "workload", Reason: "lab adapters currently support fixed serial quality text"}
	}
	if err := validateFixedOutput(workload, cfg, bundle); err != nil {
		return err
	}
	if err := evidence.ValidateCacheInputs(workload, cfg); err != nil {
		return err
	}
	if err := validateLineage(workload, cfg); err != nil {
		return err
	}
	if _, err := validatePositionCases(workload, bundle); err != nil {
		return err
	}
	cfgBundle, _ := asMap(cfg["bundle"])
	if cfgBundle["version"] != bundle["version"] {
		return &evidence.ContractError{Field: "experiment.workloads.bundle", Reason: "config and bundle version differ"}
	}
	bundleCases := map[string]bool{}
	rawCases, _ := asSlice(bundle["cases"])
	for _, rc := range rawCases {
		if cm, ok := asMap(rc); ok {
			bundleCases[stringVal(cm["case_id"])] = true
		}
	}
	caseIDs, _ := stringSlice(proto["case_ids"])
	for _, cid := range caseIDs {
		if !bundleCases[cid] {
			return &evidence.ContractError{Field: "experiment.workloads.protocol.case_ids", Reason: "case absent from bundle"}
		}
	}
	gen, _ := asMap(cfg["generation"])
	outBudget, _ := asInt64(workload["output_budget_tokens"])
	maxTok, _ := asInt64(gen["max_tokens"])
	if outBudget != maxTok {
		return &evidence.ContractError{Field: "experiment.workloads.output_budget_tokens", Reason: "differs from config"}
	}
	var inTarget, inTol int64
	if workload["input_target_tokens"] != nil {
		inTarget, _ = asInt64(workload["input_target_tokens"])
	}
	if tRaw, exists := workload["input_tolerance_tokens"]; exists && tRaw != nil {
		inTol, _ = asInt64(tRaw)
	}
	cond, _ := asMap(cfg["conditions"])
	ctxSize, _ := asInt64(cond["context_size"])
	if inTarget+inTol+outBudget > ctxSize {
		return &evidence.ContractError{Field: "experiment.workloads", Reason: "declared context budget exceeded"}
	}
	ex, _ := asMap(cfg["execution"])
	if !evidence.ValuesEqual(workload["timeout_seconds"], ex["timeout_seconds"]) {
		return &evidence.ContractError{Field: "experiment.workloads.timeout_seconds", Reason: "differs from config"}
	}
	if workload["purpose"] == "quality" && bundle["task_protocol"] == "performance" {
		return &evidence.ContractError{Field: "experiment.workloads.purpose", Reason: "performance corpus has no quality"}
	}
	return nil
}

// ReadFrozenPlan mirrors config/plan_inputs.py:read_frozen_plan_with_artifacts.
func ReadFrozenPlan(planPath string) (*FrozenPlan, error) {
	planFile, err := resolvePath(planPath)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(planFile)
	rawPlan, err := ReadDocument(planFile)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(rawPlan) {
		return nil, &evidence.ContractError{Field: "document", Reason: "invalid UTF-8"}
	}
	parsedPlan, err := canonicaljson.ParseStrict(rawPlan)
	if err != nil {
		return nil, &evidence.ContractError{Field: "document", Reason: sanitizeJSONReason(err)}
	}
	plan, ok := asMap(parsedPlan)
	if !ok || !isStrictInt(plan["schema_version"]) {
		return nil, evidence.NewEvidenceError("invalid_artifact_version")
	}
	if digestRaw, hasHash := plan["plan_sha256"]; hasHash {
		wantHash, hErr := PlanHash(plan)
		if hErr != nil || !isHex64(digestRaw) || digestRaw != wantHash {
			return nil, evidence.NewEvidenceError("plan_content_hash_mismatch")
		}
	}
	if expRaw, hasExp := plan["experiment"]; hasExp {
		exp, ok := asMap(expRaw)
		if !ok || !isStrictInt(exp["schema_version"]) {
			return nil, evidence.NewEvidenceError("invalid_artifact_version")
		}
		pVer, _ := asInt64(plan["schema_version"])
		eVer, _ := asInt64(exp["schema_version"])
		if eVer != pVer {
			return nil, evidence.NewEvidenceError("plan_version_conflict")
		}
	}
	if err := evidence.RequireCore(plan, "plan"); err != nil {
		return nil, err
	}
	exp, _ := asMap(plan["experiment"])
	if err := evidence.RequireCore(exp, "experiment"); err != nil {
		return nil, err
	}
	if err := validatePlanDocument(plan); err != nil {
		return nil, err
	}
	bindings, _ := asSlice(plan["runtime_bindings"])
	if len(bindings) == 0 {
		return nil, evidence.NewEvidenceError("plan_runtime_bindings_missing")
	}
	recompiled, err := CompilePlan(exp)
	if err != nil {
		return nil, err
	}
	if !evidence.ValuesEqual(plan["trials"], recompiled["trials"]) {
		return nil, evidence.NewEvidenceError("plan_trials_differ_from_frozen_expansion")
	}

	workloads := map[string]map[string]any{}
	rawWorkloads, _ := asSlice(exp["workloads"])
	for _, rw := range rawWorkloads {
		wm, _ := asMap(rw)
		workloads[stringVal(wm["workload_id"])] = wm
	}
	loaded := map[string]*LoadedConfig{}
	artifacts := map[string][]byte{}
	positionFamilies := map[string][]byte{}
	bundleCache := map[string]map[string]any{}
	expProfile := stringVal(exp["profile"])

	for _, rb := range bindings {
		binding, _ := asMap(rb)
		wid := stringVal(binding["workload_id"])
		workload := workloads[wid]
		cfgRef, _ := asMap(workload["config"])
		bndRef, _ := asMap(workload["bundle"])
		bindCfgRef, _ := asMap(binding["config"])

		_, cfgRaw, err := SourceBytes(root, cfgRef)
		if err != nil {
			return nil, err
		}
		_, bndRaw, err := SourceBytes(root, bndRef)
		if err != nil {
			return nil, err
		}
		cfgRel := stringVal(cfgRef["path"])
		bndRel := stringVal(bndRef["path"])
		bindCfgRel := stringVal(bindCfgRef["path"])
		artifacts[cfgRel] = cfgRaw
		artifacts[bndRel] = bndRaw

		bndSHA := stringVal(bndRef["sha256"])
		bundleDoc, cached := bundleCache[bndSHA]
		if !cached {
			if !utf8.Valid(bndRaw) {
				return nil, &evidence.ContractError{Field: "document", Reason: "invalid UTF-8"}
			}
			parsedBnd, err := canonicaljson.ParseStrict(bndRaw)
			if err != nil {
				return nil, &evidence.ContractError{Field: "document", Reason: sanitizeJSONReason(err)}
			}
			if err := evidence.RequireCore(parsedBnd, "bundle"); err != nil {
				return nil, err
			}
			bundleDoc, err = bundles.ValidateBundleBytes(bndRaw)
			if err != nil {
				return nil, err
			}
			bundleCache[bndSHA] = bundleDoc
		}

		_, snapRaw, err := SourceBytes(root, bindCfgRef)
		if err != nil {
			return nil, err
		}
		artifacts[bindCfgRel] = snapRaw
		snapshot, err := ParseJSONObject(snapRaw, "document")
		if err != nil {
			return nil, err
		}
		expected, err := NormalizedConfig(cfgRaw, cfgRel, stringVal(binding["source_directory"]), bndRel)
		if err != nil {
			return nil, err
		}
		if err := verifySnapshotMatchesExpected(snapshot, expected, cfgRaw, cfgRel); err != nil {
			return nil, err
		}
		if err := ValidateWorkloadInputs(workload, snapshot, bundleDoc, expProfile); err != nil {
			return nil, err
		}
		if err := registerPositionFamilies(workload, bundleDoc, positionFamilies); err != nil {
			return nil, err
		}
		cfgCopy := deepCopyMap(expected)
		cfgCopyBundle, _ := asMap(cfgCopy["bundle"])
		cfgCopyBundle["path"] = filepath.Join(root, filepath.FromSlash(bndRel))
		if err := validateConfigDocument("config", cfgCopy); err != nil {
			return nil, err
		}
		mediaType := "application/json"
		if strings.HasSuffix(cfgRel, ".toml") {
			mediaType = "application/toml"
		}
		loaded[wid] = &LoadedConfig{
			Source:          filepath.Join(root, filepath.FromSlash(bindCfgRel)),
			Config:          cfgCopy,
			Bundle:          deepCopyMap(bundleDoc),
			SourceData:      cfgRaw,
			SourceMediaType: mediaType,
		}
	}
	return &FrozenPlan{
		Plan:      plan,
		Workloads: loaded,
		Artifacts: artifacts,
	}, nil
}

func verifySnapshotMatchesExpected(snapshot, expected map[string]any, cfgRaw []byte, cfgRel string) error {
	snapBytes, err := canonicaljson.MarshalCompact(snapshot)
	if err != nil {
		return evidence.NewEvidenceError("plan_runtime_snapshot_differs_from_source")
	}
	expBytes, err := canonicaljson.MarshalCompact(expected)
	if err != nil {
		return evidence.NewEvidenceError("plan_runtime_snapshot_differs_from_source")
	}
	if bytes.Equal(snapBytes, expBytes) {
		return nil
	}
	var source map[string]any
	if strings.HasSuffix(cfgRel, ".toml") {
		source, err = ParseTOML(cfgRaw, "plan.config", "invalid source encoding or TOML")
	} else {
		source, err = ParseJSONObject(cfgRaw, "plan.config")
	}
	if err == nil {
		if srcModel, ok := asMap(source["model"]); ok {
			if rawLedger, exists := srcModel["component_ledger_path"]; exists {
				legacy := deepCopyMap(expected)
				if legModel, ok := asMap(legacy["model"]); ok {
					legModel["component_ledger_path"] = rawLedger
					if legBytes, lErr := canonicaljson.MarshalCompact(legacy); lErr == nil && bytes.Equal(snapBytes, legBytes) {
						return nil
					}
				}
			}
		}
	}
	return evidence.NewEvidenceError("plan_runtime_snapshot_differs_from_source")
}
