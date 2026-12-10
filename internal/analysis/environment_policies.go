package analysis

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

var (
	cpuPolicyFields = []string{
		"scaling_driver", "scaling_governor", "energy_performance_preference",
		"scaling_min_freq", "scaling_max_freq",
	}
	policyIDRe = regexp.MustCompile(`^policy[0-9]+$`)
)

// RequiresEnvMatch mirrors inferyard.contracts.environment_admission.requires_match.
func RequiresEnvMatch(conditions map[string]any, field string) bool {
	if field != "epp" {
		return true
	}
	raw, exists := conditions["require_epp_match"]
	if !exists {
		return true
	}
	return isTruthy(raw)
}

func validCPUList(raw any) ([]int64, bool) {
	items, ok := toAnySlice(raw)
	if !ok || len(items) == 0 {
		return nil, false
	}
	out := make([]int64, len(items))
	for i, item := range items {
		c, okC := strictInt(item)
		if !okC || c < 0 || c > 65535 {
			return nil, false
		}
		if i > 0 && c <= out[i-1] {
			return nil, false
		}
		out[i] = c
	}
	return out, true
}

// AssessCPUPolicies validates Linux CPUFreq policy inventory snapshots matching linux_environment.assess_cpu_policies.
func AssessCPUPolicies(snapshots []any, conditions map[string]any) map[string]any {
	reasonSet := map[string]struct{}{}
	var baseline map[string]any

	for _, rawVal := range snapshots {
		val, ok := rawVal.(map[string]any)
		if !ok || asString(val["source"]) != "linux.sysfs.cpufreq.policy.v1" {
			reasonSet["cpu_policy_inventory_missing"] = struct{}{}
			continue
		}
		online, okOnline := validCPUList(val["online_cpus"])
		policiesSlice, okPolSlice := toAnySlice(val["policies"])
		if !okOnline || !okPolSlice || len(policiesSlice) == 0 {
			reasonSet["cpu_policy_inventory_incomplete"] = struct{}{}
			continue
		}
		seen := map[string]struct{}{}
		covered := map[int64]struct{}{}
		dictPolicies := make([]map[string]any, 0, len(policiesSlice))
		for _, rawItem := range policiesSlice {
			item, okItem := rawItem.(map[string]any)
			if !okItem {
				reasonSet["cpu_policy_record_invalid"] = struct{}{}
				continue
			}
			dictPolicies = append(dictPolicies, item)
			name, okName := item["policy_id"].(string)
			_, dup := seen[name]
			if !okName || !policyIDRe.MatchString(name) || dup {
				reasonSet["cpu_policy_identity_invalid"] = struct{}{}
				continue
			}
			seen[name] = struct{}{}
			affected, okAff := validCPUList(item["affected_cpus"])
			related, okRel := validCPUList(item["related_cpus"])
			if !okAff || !okRel {
				reasonSet["cpu_policy_membership_unknown"] = struct{}{}
			} else {
				relSet := make(map[int64]struct{}, len(related))
				for _, c := range related {
					relSet[c] = struct{}{}
				}
				for _, c := range affected {
					if _, exists := covered[c]; exists {
						reasonSet["cpu_policy_membership_overlap"] = struct{}{}
					}
					covered[c] = struct{}{}
					if _, inRel := relSet[c]; !inRel {
						reasonSet["cpu_policy_membership_inconsistent"] = struct{}{}
					}
				}
			}
			for _, field := range cpuPolicyFields {
				cur := item[field]
				var okField bool
				if field == "scaling_min_freq" || field == "scaling_max_freq" {
					n, okN := strictInt(cur)
					okField = okN && n > 0
				} else {
					s, okS := cur.(string)
					okField = okS && s != ""
				}
				if !okField {
					reasonSet["cpu_policy_unknown:"+field] = struct{}{}
				}
			}
			low, okLow := strictInt(item["scaling_min_freq"])
			high, okHigh := strictInt(item["scaling_max_freq"])
			if okLow && okHigh && low > high {
				reasonSet["cpu_policy_frequency_limits_invalid"] = struct{}{}
			}
			for _, pair := range [][2]string{
				{"scaling_governor", "governor"},
				{"energy_performance_preference", "epp"},
			} {
				if frozenVal, exists := conditions[pair[1]]; exists &&
					RequiresEnvMatch(conditions, pair[1]) &&
					!deepEqualJSON(item[pair[0]], frozenVal) {
					reasonSet["cpu_policy_frozen_mismatch:"+pair[1]] = struct{}{}
				}
			}
		}
		if len(covered) != len(online) {
			reasonSet["cpu_policy_online_coverage_incomplete"] = struct{}{}
		} else {
			for _, c := range online {
				if _, ok := covered[c]; !ok {
					reasonSet["cpu_policy_online_coverage_incomplete"] = struct{}{}
					break
				}
			}
		}
		slices.SortStableFunc(dictPolicies, func(a, b map[string]any) int {
			return strings.Compare(pythonStr(a["policy_id"]), pythonStr(b["policy_id"]))
		})
		canonical := map[string]any{
			"online_cpus": online,
			"policies":    dictPolicies,
		}
		if baseline == nil {
			baseline = canonical
		} else if !deepEqualJSON(canonical, baseline) {
			reasonSet["cpu_policy_changed"] = struct{}{}
		}
	}
	reasons := sortedKeys(reasonSet)
	return map[string]any{
		"complete_and_stable": len(snapshots) > 0 && len(reasons) == 0,
		"reasons":             reasons,
		"snapshot_count":      len(snapshots),
	}
}

// AssessPowerPolicy validates macOS power policy snapshots matching macos_identity.assess_power_policy.
func AssessPowerPolicy(snapshots []any, conditions map[string]any) map[string]any {
	reasonSet := map[string]struct{}{}
	frozen := conditions["macos_power_policy"]
	if !ValidPowerPolicy(frozen) {
		reasonSet["macos_power_policy_not_frozen"] = struct{}{}
	}
	for _, value := range snapshots {
		if !ValidPowerPolicy(value) {
			reasonSet["macos_power_policy_unavailable"] = struct{}{}
		} else if !deepEqualJSON(value, frozen) {
			reasonSet["macos_power_policy_frozen_mismatch"] = struct{}{}
		}
	}
	if len(snapshots) > 1 {
		for _, value := range snapshots[1:] {
			if !deepEqualJSON(value, snapshots[0]) {
				reasonSet["macos_power_policy_changed"] = struct{}{}
				break
			}
		}
	}
	reasons := sortedKeys(reasonSet)
	return map[string]any{
		"complete_and_stable": len(snapshots) > 0 && len(reasons) == 0,
		"reasons":             reasons,
		"snapshot_count":      len(snapshots),
	}
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
