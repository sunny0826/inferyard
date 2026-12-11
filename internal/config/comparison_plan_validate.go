package config

import (
	"fmt"
	"sort"
	"strings"

	"inferyard/internal/evidence"
)

type comparisonProfileKey struct {
	kind    string
	hasName bool
	name    string
}

func isPythonTruthy(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	default:
		return true
	}
}

func comparisonProfileKeyOf(cfg map[string]any) comparisonProfileKey {
	eng, _ := asMap(cfg["engine"])
	kind := "external"
	if IsLocalConfig(cfg) {
		kind = "local"
	}
	nameVal := eng["family"]
	if !isPythonTruthy(nameVal) {
		nameVal = eng["adapter"]
	}
	if nameVal == nil {
		return comparisonProfileKey{kind: kind, hasName: false}
	}
	return comparisonProfileKey{kind: kind, hasName: true, name: fmt.Sprint(nameVal)}
}

func isSameAssetEnginePair(lf, rf string) bool {
	return (lf == "mlx-lm" && rf == "omlx") || (lf == "omlx" && rf == "mlx-lm")
}

func isCrossFormatEnginePair(lf, rf string) bool {
	return (lf == "llama-cpp" && (rf == "mlx-lm" || rf == "omlx")) ||
		(rf == "llama-cpp" && (lf == "mlx-lm" || lf == "omlx"))
}

// ConfigPairBlockers checks supported engine pairs for comparison plan freezing and reading,
// matching contracts/engine_profiles.py:config_pair_blockers.
func ConfigPairBlockers(leftCfg, rightCfg map[string]any) []string {
	if !IsLocalConfig(leftCfg) || !IsLocalConfig(rightCfg) {
		return []string{"engine_mode_requires_local_profile"}
	}
	leftEng, _ := asMap(leftCfg["engine"])
	rightEng, _ := asMap(rightCfg["engine"])
	lfVal, rfVal := leftEng["family"], rightEng["family"]
	lf, rf := stringVal(lfVal), stringVal(rfVal)

	blockers := []string{}
	if evidence.ValuesEqual(lfVal, rfVal) {
		blockers = append(blockers, "engine_family_did_not_change")
	} else if !isSameAssetEnginePair(lf, rf) && !isCrossFormatEnginePair(lf, rf) {
		blockers = append(blockers, "unsupported_engine_pair")
	}
	if isSameAssetEnginePair(lf, rf) {
		leftModel, _ := asMap(leftCfg["model"])
		rightModel, _ := asMap(rightCfg["model"])
		if stringVal(leftModel["kind"]) != "directory" || stringVal(rightModel["kind"]) != "directory" {
			blockers = append(blockers, "engine_mode_requires_directory_model")
		}
		if !evidence.ValuesEqual(leftModel["local_path"], rightModel["local_path"]) {
			blockers = append(blockers, "config.model.local_path:different")
		}
	}
	return blockers
}

func validateComparisonConfigProfiles(
	left, right map[string]map[string]any,
	prefix string,
) error {
	for _, side := range []map[string]map[string]any{left, right} {
		if len(side) == 0 {
			return &evidence.ContractError{
				Field:  prefix + ".config",
				Reason: "at least one config per side required",
			}
		}
		values := make(map[comparisonProfileKey]bool, len(side))
		for _, cfg := range side {
			if !IsLocalConfig(cfg) {
				return &evidence.ContractError{
					Field:  prefix + ".profile",
					Reason: "engine comparison requires local engine profiles",
				}
			}
			values[comparisonProfileKeyOf(cfg)] = true
		}
		if len(values) != 1 {
			return &evidence.ContractError{
				Field:  prefix + ".config",
				Reason: "one engine profile per side required",
			}
		}
		for pk := range values {
			if !pk.hasName {
				return &evidence.ContractError{
					Field:  prefix + ".engines",
					Reason: "local profile requires a family",
				}
			}
		}
	}
	keys := make([]string, 0, len(left))
	for k := range left {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if blockers := ConfigPairBlockers(left[k], right[k]); len(blockers) > 0 {
			return &evidence.ContractError{
				Field:  prefix + ".engines",
				Reason: strings.Join(blockers, "; "),
			}
		}
	}
	return nil
}

// ValidateComparisonPlan applies per-side, fresh-process, frozen hash, and engine-pair rules
// matching config/comparison_plan.py:validate_comparison_plan.
func ValidateComparisonPlan(
	plan map[string]any,
	loaded map[string]*LoadedConfig,
) ([]ComparisonSlot, error) {
	slots, err := ComparisonSlots(plan)
	if err != nil {
		return nil, err
	}
	exp, _ := asMap(plan["experiment"])
	rawWorkloads, _ := toMapSliceStrict(exp["workloads"])
	workloads := make(map[string]map[string]any, len(rawWorkloads))
	for _, w := range rawWorkloads {
		workloads[stringVal(w["workload_id"])] = w
	}
	type sideKey struct{ side, bundleKey string }
	configsSHA := map[sideKey]any{}
	bundlesSHA := map[string]any{}
	sideConfigs := map[string]map[string]map[string]any{"a": {}, "b": {}}

	for _, slot := range slots {
		lc := loaded[slot.WorkloadID]
		if lc == nil || lc.Config == nil {
			return nil, &evidence.ContractError{
				Field:  "plan.comparison.config",
				Reason: "missing loaded workload config",
			}
		}
		cfg := lc.Config
		ex, _ := asMap(cfg["execution"])
		if ex["require_fresh_process"] != true {
			return nil, &evidence.ContractError{
				Field:  "plan.comparison.fresh_process",
				Reason: "every comparison slot requires execution.require_fresh_process = true",
			}
		}
		ref := workloads[slot.WorkloadID]
		cfgRef, _ := asMap(ref["config"])
		bndRef, _ := asMap(ref["bundle"])
		sk := sideKey{side: slot.Side, bundleKey: slot.BundleKey}
		if prev, exists := configsSHA[sk]; !exists {
			configsSHA[sk] = cfgRef["sha256"]
		} else if !evidence.ValuesEqual(prev, cfgRef["sha256"]) {
			return nil, &evidence.ContractError{
				Field:  "plan.comparison.config",
				Reason: "one frozen config per side and bundle required",
			}
		}
		if prev, exists := bundlesSHA[slot.BundleKey]; !exists {
			bundlesSHA[slot.BundleKey] = bndRef["sha256"]
		} else if !evidence.ValuesEqual(prev, bndRef["sha256"]) {
			return nil, &evidence.ContractError{
				Field:  "plan.comparison.bundle",
				Reason: "one frozen bundle per comparison slot required",
			}
		}
		if _, exists := sideConfigs[slot.Side][slot.BundleKey]; !exists {
			sideConfigs[slot.Side][slot.BundleKey] = cfg
		}
	}
	if err := validateComparisonConfigProfiles(sideConfigs["a"], sideConfigs["b"], "plan.comparison"); err != nil {
		return nil, err
	}
	return slots, nil
}

// ComparisonSafety derives the merged safety policy for comparison configs,
// matching config/comparison_plan.py:comparison_safety.
func ComparisonSafety(configs []map[string]any) (map[string]any, error) {
	allHave, anyHas := true, false
	for _, c := range configs {
		if _, ok := c["safety"]; ok {
			anyHas = true
		} else {
			allHave = false
		}
	}
	if !allHave {
		if anyHas {
			return nil, &evidence.ContractError{
				Field:  "compare_plan.profile",
				Reason: "mixed local and external engine profiles are not comparable",
			}
		}
		return nil, nil
	}
	if len(configs) == 0 {
		return nil, nil
	}
	var minInterval pyNum
	haveInterval, checkEnv := false, false
	for _, c := range configs {
		policy, _ := asMap(c["safety"])
		interval, ok := toPyNum(policy["interval_seconds"])
		if !ok {
			return nil, &evidence.ContractError{
				Field:  "config.safety.interval_seconds",
				Reason: "invalid type or non-finite number",
			}
		}
		if !haveInterval || interval.f < minInterval.f {
			minInterval, haveInterval = interval, true
		}
		if policy["check_environment"] == true {
			checkEnv = true
		}
	}
	return map[string]any{
		"interval_seconds":         minInterval.toAny(),
		"check_environment":        checkEnv,
		"max_external_cpu_percent": nil,
	}, nil
}
