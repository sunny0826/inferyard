package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// ComparisonPlanOptions configures previewing or freezing a six-block engine comparison plan
// (engine-comparison-plan.v1), matching config/comparison_plan.py:freeze.
type ComparisonPlanOptions struct {
	// LeftConfigs are raw config paths for side A (verbatim; not trimmed or pre-cleaned).
	LeftConfigs []string
	// RightConfigs are raw config paths for side B (verbatim; not trimmed or pre-cleaned).
	RightConfigs []string
	// Bundles are optional registered bundle names or raw file paths; empty defaults to bundles.DefaultBundles().
	Bundles []string
	// ExperimentID optionally overrides the generated experiment_id.
	ExperimentID string
	// HasExperimentID marks ExperimentID as explicitly supplied even when empty (matching Python override is not None).
	HasExperimentID bool
	// Destination is the output directory for FreezeComparisonPlan / WriteComparisonPlan (empty previews without writing).
	Destination string
}

type comparisonWorkloadItem struct {
	block        int
	side         string
	key          string
	config       map[string]any
	configPath   string
	configSHA256 string
	bundleSHA256 string
	cases        []string
	bundle       map[string]any
}

func buildSideWorkloads(
	side string,
	configs map[string]comparisonSideConfig,
	order []string,
	files map[string][]byte,
) ([]comparisonWorkloadItem, error) {
	var workloads []comparisonWorkloadItem
	for _, key := range order {
		entry := configs[key]
		cfgCopy := deepCopyMap(entry.loaded.Config)
		cfgBundle, _ := asMap(cfgCopy["bundle"])
		cfgExec, _ := asMap(cfgCopy["execution"])
		cfgBundle["path"] = fmt.Sprintf("bundle-%s.json", key)
		cfgExec["require_fresh_process"] = true
		cfgPath := fmt.Sprintf("%s-%s-config.json", side, key)
		payload, err := canonicaljson.MarshalCompact(cfgCopy)
		if err != nil {
			return nil, err
		}
		files[cfgPath] = payload
		files[fmt.Sprintf("bundle-%s.json", key)] = entry.bundleRaw

		rawCases, _ := asSlice(entry.bundle["cases"])
		cases := make([]string, len(rawCases))
		for i, rc := range rawCases {
			cm, _ := asMap(rc)
			cases[i] = stringVal(cm["case_id"])
		}
		cfgSHA := evidence.SHA256Bytes(payload)
		bndSHA := evidence.SHA256Bytes(entry.bundleRaw)
		for block := 1; block <= ComparisonBlocks; block++ {
			if ComparisonSlotSide(block) != side {
				continue
			}
			workloads = append(workloads, comparisonWorkloadItem{
				block: block, side: side, key: key, config: cfgCopy,
				configPath: cfgPath, configSHA256: cfgSHA, bundleSHA256: bndSHA,
				cases: cases, bundle: entry.bundle,
			})
		}
	}
	return workloads, nil
}

func buildComparisonDefinition(item comparisonWorkloadItem) (map[string]any, comparisonWorkloadLimit, error) {
	limit := int64(len(item.cases))
	overhead, err := comparisonOverheadNum(item.config, limit)
	if err != nil {
		return nil, comparisonWorkloadLimit{}, err
	}
	ex, _ := asMap(item.config["execution"])
	timeout, ok := toPyNum(ex["timeout_seconds"])
	if !ok {
		return nil, comparisonWorkloadLimit{}, &evidence.ContractError{
			Field:  "config.execution.timeout_seconds",
			Reason: "invalid type or non-finite number",
		}
	}
	gen, _ := asMap(item.config["generation"])
	purpose := "quality"
	if stringVal(item.bundle["task_protocol"]) == "performance" {
		purpose = "performance"
	}
	def := map[string]any{
		"workload_id":             ComparisonSlotID(item.block, item.side, item.key),
		"purpose":                 purpose,
		"config":                  map[string]any{"path": item.configPath, "sha256": item.configSHA256},
		"bundle":                  map[string]any{"path": fmt.Sprintf("bundle-%s.json", item.key), "sha256": item.bundleSHA256},
		"protocol":                map[string]any{"kind": "fixed", "case_ids": stringSliceToAny(item.cases)},
		"repeats":                 int64(1),
		"timeout_seconds":         timeout.toAny(),
		"overhead_budget_seconds": overhead.toAny(),
		"input_target_tokens":     nil,
		"output_budget_tokens":    normalizeIntValue(gen["max_tokens"]),
	}
	limitNum := pyNum{isFloat: false, i: limit, f: float64(limit)}
	return def, comparisonWorkloadLimit{limit: limit, total: addPyNum(mulPyNum(limitNum, timeout), overhead)}, nil
}

func buildComparisonInputs(opts ComparisonPlanOptions) (map[string]any, map[string][]byte, error) {
	expected, expectedOrder, err := loadComparisonBundles(opts.Bundles)
	if err != nil {
		return nil, nil, err
	}
	left, leftOrder, err := loadComparisonSideConfigs(opts.LeftConfigs)
	if err != nil {
		return nil, nil, err
	}
	right, rightOrder, err := loadComparisonSideConfigs(opts.RightConfigs)
	if err != nil {
		return nil, nil, err
	}
	if err := requireComparisonCoverage(left, right, expected); err != nil {
		return nil, nil, err
	}
	if err := requireComparisonBundleContent(left, right, expected, expectedOrder); err != nil {
		return nil, nil, err
	}
	leftCfg := make(map[string]map[string]any, len(left))
	for k, v := range left {
		leftCfg[k] = v.loaded.Config
	}
	rightCfg := make(map[string]map[string]any, len(right))
	for k, v := range right {
		rightCfg[k] = v.loaded.Config
	}
	if err := validateComparisonConfigProfiles(leftCfg, rightCfg, "compare_plan"); err != nil {
		return nil, nil, err
	}
	leftName := comparisonProfileKeyOf(leftCfg[leftOrder[0]]).name
	rightName := comparisonProfileKeyOf(rightCfg[rightOrder[0]]).name
	expID, err := comparisonExperimentID(leftName, rightName, opts.ExperimentID, opts.HasExperimentID)
	if err != nil {
		return nil, nil, err
	}

	files := make(map[string][]byte)
	aWorkloads, err := buildSideWorkloads("a", left, leftOrder, files)
	if err != nil {
		return nil, nil, err
	}
	bWorkloads, err := buildSideWorkloads("b", right, rightOrder, files)
	if err != nil {
		return nil, nil, err
	}
	allWorkloads := append(aWorkloads, bWorkloads...)
	bundleRank := make(map[string]int, len(expectedOrder))
	for i, k := range expectedOrder {
		bundleRank[k] = i
	}
	sort.Slice(allWorkloads, func(i, j int) bool {
		if allWorkloads[i].block != allWorkloads[j].block {
			return allWorkloads[i].block < allWorkloads[j].block
		}
		return bundleRank[allWorkloads[i].key] < bundleRank[allWorkloads[j].key]
	})

	definitions := make([]any, 0, len(allWorkloads))
	limits := make([]comparisonWorkloadLimit, 0, len(allWorkloads))
	for _, item := range allWorkloads {
		def, lim, dErr := buildComparisonDefinition(item)
		if dErr != nil {
			return nil, nil, dErr
		}
		definitions = append(definitions, def)
		limits = append(limits, lim)
	}
	allConfigs := make([]map[string]any, 0, len(leftOrder)+len(rightOrder))
	for _, k := range leftOrder {
		allConfigs = append(allConfigs, left[k].loaded.Config)
	}
	for _, k := range rightOrder {
		allConfigs = append(allConfigs, right[k].loaded.Config)
	}
	safety, err := ComparisonSafety(allConfigs)
	if err != nil {
		return nil, nil, err
	}
	experiment := map[string]any{
		"schema_version":      int64(SchemaVersion),
		"experiment_id":       expID,
		"name":                "Engine comparison: " + expID,
		"definition_versions": DefaultDefinitionVersions(),
		"execution":           FixedSerialExecution(),
		"comparison":          map[string]any{"mode": "engine", "factor": nil},
		"budget":              comparisonBudget(allConfigs, limits),
		"workloads":           definitions,
	}
	if safety != nil {
		experiment["safety"] = safety
	}
	return experiment, files, nil
}

// FreezeComparisonPlan validates and freezes one six-block engine comparison plan.
// When opts.Destination is empty it previews without writing to disk.
func FreezeComparisonPlan(opts ComparisonPlanOptions) (map[string]any, error) {
	experiment, files, err := buildComparisonInputs(opts)
	if err != nil {
		return nil, err
	}
	destPath := ""
	if opts.Destination != "" {
		if _, statErr := os.Stat(opts.Destination); statErr == nil {
			return nil, &evidence.ContractError{
				Field:  "compare_plan.out",
				Reason: "output directory must not exist",
			}
		}
		var resErr error
		destPath, resErr = evidence.ResolvePath(opts.Destination)
		if resErr != nil {
			return nil, resErr
		}
	}
	tmpDir, err := os.MkdirTemp("", "inferyard-compare-plan-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	root := filepath.Join(tmpDir, "source")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(root, name), raw, 0o644); err != nil {
			return nil, err
		}
	}
	expBytes, err := canonicaljson.MarshalCompact(experiment)
	if err != nil {
		return nil, err
	}
	sourcePath := filepath.Join(root, "experiment.json")
	if err := os.WriteFile(sourcePath, expBytes, 0o644); err != nil {
		return nil, err
	}
	previewDir := filepath.Join(tmpDir, "plan")
	if _, err := WritePlan(sourcePath, previewDir, ""); err != nil {
		return nil, err
	}
	fp, err := ReadFrozenPlan(filepath.Join(previewDir, "plan.json"))
	if err != nil {
		return nil, err
	}
	slots, err := ValidateComparisonPlan(fp.Plan, fp.Workloads)
	if err != nil {
		return nil, err
	}
	if len(slots) == 0 {
		return nil, &evidence.ContractError{
			Field:  "compare_plan.workloads",
			Reason: "comparison plan has no slots",
		}
	}
	if destPath == "" {
		return fp.Plan, nil
	}
	return WritePlan(sourcePath, destPath, "")
}

// PrepareComparisonPlan previews one six-block comparison plan without writing to disk.
func PrepareComparisonPlan(opts ComparisonPlanOptions) (map[string]any, error) {
	opts.Destination = ""
	return FreezeComparisonPlan(opts)
}

// WriteComparisonPlan freezes one six-block comparison plan into opts.Destination.
func WriteComparisonPlan(opts ComparisonPlanOptions) (map[string]any, error) {
	if opts.Destination == "" {
		return nil, &evidence.ContractError{
			Field:  "compare_plan.out",
			Reason: "output directory required",
		}
	}
	return FreezeComparisonPlan(opts)
}
