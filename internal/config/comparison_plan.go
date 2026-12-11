package config

import (
	"fmt"
	"regexp"
	"strconv"

	"inferyard/internal/evidence"
)

const (
	// ComparisonPlanDefinition matches config/comparison_plan.py:DEFINITION.
	ComparisonPlanDefinition = "engine-comparison-plan.v1"
	// ComparisonBlocks is the frozen interleaved block count.
	ComparisonBlocks = 6
)

var (
	comparisonBundleKeys = map[string]string{
		"zh-core":        "core",
		"zh-core-v3":     "core",
		"zh-svg-pelican": "pelican",
	}
	comparisonSlotRe = regexp.MustCompile(`^block-(\d{2})-([ab])-(.+)$`)
)

// ComparisonSlot describes one frozen slot in an engine-comparison-plan.v1 plan.
type ComparisonSlot struct {
	Block      int
	Side       string
	BundleKey  string
	WorkloadID string
	TrialID    string
}

// ComparisonSlotSide returns "a" for odd blocks and "b" for even blocks.
func ComparisonSlotSide(block int) string {
	if block%2 != 0 {
		return "a"
	}
	return "b"
}

// ComparisonSlotID builds the canonical workload_id for one comparison block slot.
func ComparisonSlotID(block int, side, bundleKey string) string {
	return fmt.Sprintf("block-%02d-%s-%s", block, side, bundleKey)
}

// ComparisonBundleKey maps a bundle document to its short workload key.
func ComparisonBundleKey(bundle map[string]any) (string, error) {
	if bundle == nil {
		return "", &evidence.ContractError{
			Field:  "compare_plan.bundle",
			Reason: "bundle id is not a valid workload identifier",
		}
	}
	id, ok := bundle["bundle_id"].(string)
	if !ok {
		return "", &evidence.ContractError{
			Field:  "compare_plan.bundle",
			Reason: "bundle id is not a valid workload identifier",
		}
	}
	if mapped, exists := comparisonBundleKeys[id]; exists {
		return mapped, nil
	}
	if !identifierRe.MatchString(id) {
		return "", &evidence.ContractError{
			Field:  "compare_plan.bundle",
			Reason: "bundle id is not a valid workload identifier",
		}
	}
	return id, nil
}

type parsedComparisonWorkload struct {
	block    int
	side     string
	key      string
	workload map[string]any
}

func parseComparisonWorkloads(workloads []map[string]any) ([]parsedComparisonWorkload, error) {
	parsed := make([]parsedComparisonWorkload, 0, len(workloads))
	for _, w := range workloads {
		wid, ok := w["workload_id"].(string)
		if !ok {
			return nil, &evidence.ContractError{
				Field:  "plan.workloads.workload_id",
				Reason: "workload id must be block-NN-[ab]-<bundle>",
			}
		}
		m := comparisonSlotRe.FindStringSubmatch(wid)
		if m == nil {
			return nil, &evidence.ContractError{
				Field:  "plan.workloads.workload_id",
				Reason: "workload id must be block-NN-[ab]-<bundle>",
			}
		}
		blockNum, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, &evidence.ContractError{
				Field:  "plan.workloads.workload_id",
				Reason: "workload id must be block-NN-[ab]-<bundle>",
			}
		}
		parsed = append(parsed, parsedComparisonWorkload{
			block: blockNum, side: m[2], key: m[3], workload: w,
		})
	}
	return parsed, nil
}

func frozenComparisonSlotError(
	position int,
	item parsedComparisonWorkload,
	trial map[string]any,
	keys []string,
) string {
	expectedBlock := position/len(keys) + 1
	expectedKey := keys[position%len(keys)]
	wid := stringVal(item.workload["workload_id"])
	if item.block != expectedBlock || item.key != expectedKey ||
		item.side != ComparisonSlotSide(item.block) ||
		wid != ComparisonSlotID(item.block, item.side, item.key) {
		return "blocks, sides or bundle order are not frozen plan order"
	}
	proto, _ := asMap(item.workload["protocol"])
	repeats, okRep := asInt64(item.workload["repeats"])
	if stringVal(proto["kind"]) != "fixed" || !isStrictInt(item.workload["repeats"]) || !okRep || repeats != 1 {
		return "comparison slots require one fixed trial"
	}
	repIdx, okRI := asInt64(trial["repeat_index"])
	if stringVal(trial["workload_id"]) != wid ||
		!isStrictInt(trial["repeat_index"]) || !okRI || repIdx != 0 ||
		trial["requires_service_handoff"] != true {
		return "trial does not match its frozen slot"
	}
	return ""
}

func toMapSliceStrict(v any) ([]map[string]any, bool) {
	raw, ok := asSlice(v)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, len(raw))
	for i, item := range raw {
		m, mOK := asMap(item)
		if !mOK {
			return nil, false
		}
		out[i] = m
	}
	return out, true
}

// ComparisonSlots validates and returns frozen slots in execution order,
// matching config/comparison_plan.py:comparison_slots.
func ComparisonSlots(plan map[string]any) ([]ComparisonSlot, error) {
	if plan == nil {
		return nil, &evidence.ContractError{
			Field:  "plan.comparison",
			Reason: ComparisonPlanDefinition + " requires comparison.mode engine",
		}
	}
	exp, okExp := asMap(plan["experiment"])
	comp, okComp := asMap(exp["comparison"])
	factorVal, hasFactor := comp["factor"]
	if !okExp || !okComp || len(comp) != 2 || comp["mode"] != "engine" || !hasFactor || factorVal != nil {
		return nil, &evidence.ContractError{
			Field:  "plan.comparison",
			Reason: ComparisonPlanDefinition + " requires comparison.mode engine",
		}
	}
	workloads, okW := toMapSliceStrict(exp["workloads"])
	trials, okT := toMapSliceStrict(plan["trials"])
	if !okW || len(workloads) == 0 || !okT {
		return nil, &evidence.ContractError{
			Field:  "plan.workloads",
			Reason: ComparisonPlanDefinition + " requires workloads and trials",
		}
	}
	parsed, err := parseComparisonWorkloads(workloads)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, 2)
	seenKeys := make(map[string]bool, 2)
	for _, item := range parsed {
		if item.block == 1 {
			keys = append(keys, item.key)
			seenKeys[item.key] = true
		}
	}
	if (len(keys) != 1 && len(keys) != 2) || len(seenKeys) != len(keys) {
		return nil, &evidence.ContractError{
			Field:  "plan.workloads",
			Reason: "one or two bundle workloads per block required",
		}
	}
	if len(parsed) != ComparisonBlocks*len(keys) || len(trials) != len(parsed) {
		return nil, &evidence.ContractError{
			Field:  "plan.workloads",
			Reason: fmt.Sprintf("exactly %d complete blocks required", ComparisonBlocks),
		}
	}
	slots := make([]ComparisonSlot, len(parsed))
	for pos, item := range parsed {
		if msg := frozenComparisonSlotError(pos, item, trials[pos], keys); msg != "" {
			return nil, &evidence.ContractError{Field: "plan.comparison", Reason: msg}
		}
		slots[pos] = ComparisonSlot{
			Block:      item.block,
			Side:       item.side,
			BundleKey:  item.key,
			WorkloadID: stringVal(item.workload["workload_id"]),
			TrialID:    stringVal(trials[pos]["trial_id"]),
		}
	}
	return slots, nil
}

// IsComparisonPlan reports whether plan satisfies engine-comparison-plan.v1 slot geometry.
func IsComparisonPlan(plan map[string]any) bool {
	slots, err := ComparisonSlots(plan)
	return err == nil && len(slots) > 0
}
