package analysis

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

const (
	// ComparisonPlanDefinition matches config/comparison_plan.py:DEFINITION.
	ComparisonPlanDefinition = "engine-comparison-plan.v1"
	// ComparisonBlocks is the frozen interleaved block count.
	ComparisonBlocks = 6
)

var comparisonSlotRe = regexp.MustCompile(`^block-(\d{2})-([ab])-(.+)$`)

// ComparisonSlot describes one frozen slot in an engine-comparison-plan.v1 plan.
type ComparisonSlot struct {
	Block      int
	Side       string
	BundleKey  string
	WorkloadID string
	TrialID    string
}

// SlotLabel serializes one ComparisonSlot into its canonical report map shape.
func SlotLabel(slot ComparisonSlot) map[string]any {
	return map[string]any{
		"trial_id":    slot.TrialID,
		"workload_id": slot.WorkloadID,
		"block":       slot.Block,
		"side":        slot.Side,
		"bundle_key":  slot.BundleKey,
	}
}

func comparisonSlotSide(block int) string {
	if block%2 == 1 {
		return "a"
	}
	return "b"
}

func comparisonSlotID(block int, side, bundleKey string) string {
	return fmt.Sprintf("block-%02d-%s-%s", block, side, bundleKey)
}

type parsedWorkloadSlot struct {
	block    int
	side     string
	key      string
	workload map[string]any
}

func parseComparisonWorkloads(workloads []map[string]any) ([]parsedWorkloadSlot, error) {
	parsed := make([]parsedWorkloadSlot, 0, len(workloads))
	for _, w := range workloads {
		wid, ok := w["workload_id"].(string)
		if !ok {
			return nil, &ContractError{Field: "plan.workloads.workload_id", Reason: "workload id must be block-NN-[ab]-<bundle>"}
		}
		m := comparisonSlotRe.FindStringSubmatch(wid)
		if m == nil {
			return nil, &ContractError{Field: "plan.workloads.workload_id", Reason: "workload id must be block-NN-[ab]-<bundle>"}
		}
		blockNum, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, &ContractError{Field: "plan.workloads.workload_id", Reason: "workload id must be block-NN-[ab]-<bundle>"}
		}
		parsed = append(parsed, parsedWorkloadSlot{block: blockNum, side: m[2], key: m[3], workload: w})
	}
	return parsed, nil
}

func frozenSlotError(pos int, item parsedWorkloadSlot, trial map[string]any, keys []string) string {
	expectedBlock := pos/len(keys) + 1
	expectedKey := keys[pos%len(keys)]
	if item.block != expectedBlock || item.key != expectedKey ||
		item.side != comparisonSlotSide(item.block) ||
		asString(item.workload["workload_id"]) != comparisonSlotID(item.block, item.side, item.key) {
		return "blocks, sides or bundle order are not frozen plan order"
	}
	proto := asMap(item.workload["protocol"])
	rep, okRep := strictInt(item.workload["repeats"])
	if asString(proto["kind"]) != "fixed" || !okRep || rep != 1 {
		return "comparison slots require one fixed trial"
	}
	repIdx, okRI := strictInt(trial["repeat_index"])
	if asString(trial["workload_id"]) != asString(item.workload["workload_id"]) ||
		!okRI || repIdx != 0 || trial["requires_service_handoff"] != true {
		return "trial does not match its frozen slot"
	}
	return ""
}

// ComparisonSlots validates and returns frozen slots in execution order,
// matching cli/src/inferyard/config/comparison_plan.py:comparison_slots.
func ComparisonSlots(plan map[string]any) ([]ComparisonSlot, error) {
	if plan == nil {
		return nil, &ContractError{Field: "plan.comparison", Reason: ComparisonPlanDefinition + " requires comparison.mode engine"}
	}
	exp := asMap(plan["experiment"])
	comp := asMap(exp["comparison"])
	if exp == nil || comp == nil || len(comp) != 2 || comp["mode"] != "engine" || comp["factor"] != nil {
		return nil, &ContractError{Field: "plan.comparison", Reason: ComparisonPlanDefinition + " requires comparison.mode engine"}
	}
	rawW, okW := toAnySlice(exp["workloads"])
	rawT, okT := toAnySlice(plan["trials"])
	if !okW || len(rawW) == 0 || !okT {
		return nil, &ContractError{Field: "plan.workloads", Reason: ComparisonPlanDefinition + " requires workloads and trials"}
	}
	workloads := asMapSlice(exp["workloads"])
	trials := asMapSlice(plan["trials"])
	if len(workloads) != len(rawW) || len(trials) != len(rawT) {
		return nil, &ContractError{Field: "plan.workloads", Reason: ComparisonPlanDefinition + " requires workloads and trials"}
	}
	parsed, err := parseComparisonWorkloads(workloads)
	if err != nil {
		return nil, err
	}
	keys := []string{}
	seenKeys := map[string]bool{}
	for _, item := range parsed {
		if item.block == 1 {
			keys = append(keys, item.key)
			seenKeys[item.key] = true
		}
	}
	if (len(keys) != 1 && len(keys) != 2) || len(seenKeys) != len(keys) {
		return nil, &ContractError{Field: "plan.workloads", Reason: "one or two bundle workloads per block required"}
	}
	if len(parsed) != ComparisonBlocks*len(keys) || len(trials) != len(parsed) {
		return nil, &ContractError{
			Field:  "plan.workloads",
			Reason: fmt.Sprintf("exactly %d complete blocks required", ComparisonBlocks),
		}
	}
	slots := make([]ComparisonSlot, len(parsed))
	for pos, item := range parsed {
		if msg := frozenSlotError(pos, item, trials[pos], keys); msg != "" {
			return nil, &ContractError{Field: "plan.comparison", Reason: msg}
		}
		slots[pos] = ComparisonSlot{
			Block:      item.block,
			Side:       item.side,
			BundleKey:  item.key,
			WorkloadID: asString(item.workload["workload_id"]),
			TrialID:    asString(trials[pos]["trial_id"]),
		}
	}
	return slots, nil
}

// IsComparisonPlan reports whether plan satisfies engine-comparison-plan.v1 slot geometry.
func IsComparisonPlan(plan map[string]any) bool {
	slots, err := ComparisonSlots(plan)
	return err == nil && len(slots) > 0
}

type configProfileKey struct {
	kind   string
	hasFam bool
	name   string
}

func profileKeyForConfig(cfg map[string]any) configProfileKey {
	eng := asMap(cfg["engine"])
	kind := "external"
	if evidence.IsLocalConfig(cfg) {
		kind = "local"
	}
	nameVal := eng["family"]
	if !isTruthy(nameVal) {
		nameVal = eng["adapter"]
	}
	if nameVal == nil {
		return configProfileKey{kind: kind, hasFam: false}
	}
	return configProfileKey{kind: kind, hasFam: true, name: pythonStr(nameVal)}
}

func validateComparisonConfigProfiles(left, right map[string]map[string]any, prefix string) error {
	for _, side := range []map[string]map[string]any{left, right} {
		if len(side) == 0 {
			return &ContractError{Field: prefix + ".config", Reason: "at least one config per side required"}
		}
		profiles := map[configProfileKey]bool{}
		for _, cfg := range side {
			if !evidence.IsLocalConfig(cfg) {
				return &ContractError{Field: prefix + ".profile", Reason: "engine comparison requires local engine profiles"}
			}
			profiles[profileKeyForConfig(cfg)] = true
		}
		if len(profiles) != 1 {
			return &ContractError{Field: prefix + ".config", Reason: "one engine profile per side required"}
		}
		for pk := range profiles {
			if !pk.hasFam {
				return &ContractError{Field: prefix + ".engines", Reason: "local profile requires a family"}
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
			return &ContractError{Field: prefix + ".engines", Reason: strings.Join(blockers, "; ")}
		}
	}
	return nil
}

// ValidateComparisonPlan enforces all per-side, fresh-process, bundle, and engine pair rules,
// matching cli/src/inferyard/config/comparison_plan.py:validate_comparison_plan.
func ValidateComparisonPlan(
	plan map[string]any,
	workloads map[string]*config.LoadedConfig,
) (map[string]any, []map[string]any, error) {
	slots, err := ComparisonSlots(plan)
	if err != nil {
		return nil, nil, err
	}
	exp := asMap(plan["experiment"])
	byWorkload := map[string]map[string]any{}
	for _, w := range asMapSlice(exp["workloads"]) {
		byWorkload[asString(w["workload_id"])] = w
	}
	type sideBundle struct {
		side, bundleKey string
	}
	configsSHA := map[sideBundle]any{}
	bundlesSHA := map[string]any{}
	sideConfigs := map[string]map[string]map[string]any{"a": {}, "b": {}}
	slotRows := make([]map[string]any, 0, len(slots))

	for _, slot := range slots {
		lc := workloads[slot.WorkloadID]
		if lc == nil || lc.Config == nil {
			return nil, nil, &ContractError{Field: "plan.comparison.config", Reason: "missing loaded workload config"}
		}
		cfg := lc.Config
		if asMap(cfg["execution"])["require_fresh_process"] != true {
			return nil, nil, &ContractError{
				Field:  "plan.comparison.fresh_process",
				Reason: "every comparison slot requires execution.require_fresh_process = true",
			}
		}
		ref := byWorkload[slot.WorkloadID]
		cfgSHA := asMap(ref["config"])["sha256"]
		bndSHA := asMap(ref["bundle"])["sha256"]
		sb := sideBundle{slot.Side, slot.BundleKey}
		if prev, exists := configsSHA[sb]; !exists {
			configsSHA[sb] = cfgSHA
		} else if !deepEqualJSON(prev, cfgSHA) {
			return nil, nil, &ContractError{Field: "plan.comparison.config", Reason: "one frozen config per side and bundle required"}
		}
		if prev, exists := bundlesSHA[slot.BundleKey]; !exists {
			bundlesSHA[slot.BundleKey] = bndSHA
		} else if !deepEqualJSON(prev, bndSHA) {
			return nil, nil, &ContractError{Field: "plan.comparison.bundle", Reason: "one frozen bundle per comparison slot required"}
		}
		if _, exists := sideConfigs[slot.Side][slot.BundleKey]; !exists {
			sideConfigs[slot.Side][slot.BundleKey] = cfg
		}
		slotRows = append(slotRows, SlotLabel(slot))
	}
	if err := validateComparisonConfigProfiles(sideConfigs["a"], sideConfigs["b"], "plan.comparison"); err != nil {
		return nil, nil, err
	}
	meta := map[string]any{
		"definition":  ComparisonPlanDefinition,
		"plan_sha256": plan["plan_sha256"],
		"bundles":     bundlesSHA,
		"sides":       map[string]any{"a": sideConfigs["a"], "b": sideConfigs["b"]},
	}
	return meta, slotRows, nil
}
