package analysis

import (
	"math"
	"slices"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
)

const (
	cacheProtocolPrism      = "prism_prefix_reuse.v1"
	engineComparisonPending = "engine_verdict_requires_block_comparison"
)

var (
	locationFlags = map[string]bool{
		"-m": true, "--model": true, "--host": true, "--port": true, "-a": true, "--alias": true,
	}
	legacyIdentityRoles = []string{"measurement", "scoring", "presentation"}
)

// ComparableArguments removes location flags and any extra excluded flags from startup_args,
// matching comparison_helpers.comparable_arguments and comparison.normalized_args.
func ComparableArguments(args []string, extraExcluded ...string) []string {
	out := stripFlags(args, locationFlags)
	if len(extraExcluded) == 0 {
		return out
	}
	extra := make(map[string]bool, len(extraExcluded))
	for _, f := range extraExcluded {
		extra[f] = true
	}
	return stripFlags(out, extra)
}

func stripFlags(args []string, flags map[string]bool) []string {
	result := make([]string, 0, len(args))
	skip := false
	for _, arg := range args {
		if skip {
			skip = false
			continue
		}
		if flags[arg] {
			skip = true
			continue
		}
		name, _, _ := strings.Cut(arg, "=")
		if !flags[name] {
			result = append(result, arg)
		}
	}
	return result
}

func pathGet(data map[string]any, path string) any {
	var cur any = data
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		v, exists := m[key]
		if !exists {
			return nil
		}
		cur = v
	}
	return cur
}

func mapGetDefault(m map[string]any, key string, def any) any {
	if m == nil {
		return def
	}
	if v, exists := m[key]; exists {
		return v
	}
	return def
}

func isKnownValue(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return x != "" && x != "unknown"
	case map[string]any:
		if len(x) == 0 {
			return false
		}
		for _, val := range x {
			if !isKnownValue(val) {
				return false
			}
		}
		return true
	default:
		if items, ok := toAnySlice(v); ok {
			for _, item := range items {
				if !isKnownValue(item) {
					return false
				}
			}
			return true
		}
		return true
	}
}

func trialWorkload(td *TrialData) (map[string]any, bool) {
	if td == nil || td.Plan == nil || td.Run == nil {
		return nil, false
	}
	tid := td.Run["trial_id"]
	var wid any
	foundTrial := false
	for _, t := range asMapSlice(td.Plan["trials"]) {
		if deepEqualJSON(t["trial_id"], tid) {
			wid = t["workload_id"]
			foundTrial = true
			break
		}
	}
	if !foundTrial {
		return nil, false
	}
	for _, w := range asMapSlice(asMap(td.Plan["experiment"])["workloads"]) {
		if deepEqualJSON(w["workload_id"], wid) {
			return w, true
		}
	}
	return nil, false
}

func requireID(cond bool, msg string) error {
	if !cond {
		return &ContractError{Field: "implementation_identity", Reason: msg}
	}
	return nil
}

func hasExactMapKeys(m map[string]any, keys ...string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func isStrictlySortedUnique(items []string) bool {
	for i := 1; i < len(items); i++ {
		if items[i] <= items[i-1] {
			return false
		}
	}
	return true
}

func legacyRoleIdentities(value any) (map[string]any, error) {
	if value == nil {
		return map[string]any{"measurement": nil, "scoring": nil, "presentation": nil}, nil
	}
	m, ok := value.(map[string]any)
	if err := requireID(
		ok && hasExactMapKeys(m, "definition", "measurement", "scoring", "presentation") &&
			asString(m["definition"]) == "implementation-identity.v1",
		"invalid identity structure",
	); err != nil {
		return nil, err
	}
	out := make(map[string]any, 3)
	for _, role := range legacyIdentityRoles {
		entry, ok := m[role].(map[string]any)
		files, okFiles := toAnySlice(entry["files"])
		deps, okDeps := toAnySlice(entry["dependencies"])
		if err := requireID(
			ok && hasExactMapKeys(entry, "files", "dependencies", "sha256") &&
				okFiles && len(files) > 0 && okDeps && len(deps) > 0 && IsHex(entry["sha256"], 64),
			"invalid role entry",
		); err != nil {
			return nil, err
		}
		names := make([]string, 0, len(files))
		for _, rawRow := range files {
			row, okRow := rawRow.(map[string]any)
			p, okP := row["path"].(string)
			if err := requireID(
				okRow && hasExactMapKeys(row, "path", "sha256") && okP && p != "" && IsHex(row["sha256"], 64),
				"invalid file entry",
			); err != nil {
				return nil, err
			}
			names = append(names, p)
		}
		depNames := make([]string, 0, len(deps))
		missingVersion := false
		for _, rawDep := range deps {
			dep, okDep := rawDep.(map[string]any)
			name, okN := dep["name"].(string)
			ver, reason := dep["version"], dep["reason"]
			verStr, verIsStr := ver.(string)
			reasonStr, reasonIsStr := reason.(string)
			verOK := ver == nil || (verIsStr && verStr != "")
			reasonOK := reason == nil || (reasonIsStr && reasonStr != "")
			if err := requireID(
				okDep && hasExactMapKeys(dep, "name", "version", "reason") &&
					okN && name != "" && verOK && reasonOK && (ver == nil) == (reason != nil),
				"invalid dependency entry",
			); err != nil {
				return nil, err
			}
			depNames = append(depNames, name)
			if ver == nil {
				missingVersion = true
			}
		}
		if err := requireID(
			isStrictlySortedUnique(names) && isStrictlySortedUnique(depNames),
			"duplicate or unordered entries",
		); err != nil {
			return nil, err
		}
		for _, n := range names {
			if strings.HasPrefix(n, "/") || strings.Contains(n, `\`) || slices.Contains(strings.Split(n, "/"), "..") {
				return nil, &ContractError{Field: "implementation_identity", Reason: "invalid relative path"}
			}
		}
		withoutSHA := map[string]any{"files": entry["files"], "dependencies": entry["dependencies"]}
		dig, err := canonicaljson.Digest(withoutSHA, false)
		if err != nil {
			return nil, &ContractError{Field: "implementation_identity", Reason: "content digest mismatch"}
		}
		if err := requireID(asString(entry["sha256"]) == dig, "content digest mismatch"); err != nil {
			return nil, err
		}
		if missingVersion {
			out[role] = nil
		} else {
			out[role] = entry["sha256"]
		}
	}
	return out, nil
}

func cacheQualification(td *TrialData, workload map[string]any) []string {
	if asString(workload["cache_protocol"]) != cacheProtocolPrism {
		return []string{"cache_protocol_not_frozen"}
	}
	obs := asMap(td.Summary["cache_observations"])
	if obs == nil || asString(obs["definition"]) != "observed_prefix_reuse_sequence.v1" {
		return []string{"cache_observations_missing"}
	}
	policy := asString(asMap(td.Config["conditions"])["cache_policy"])
	if policy != "enabled" && policy != "disabled" {
		return []string{"cache_policy_unknown"}
	}
	warmupsRaw := asMap(td.Config["execution"])["warmup_count"]
	if !IsNonNegInt(warmupsRaw, 3) {
		return []string{"cache_warmup_history_unknown"}
	}
	warmups, _ := strictInt(warmupsRaw)
	requests, rows := td.Requests, asMapSlice(obs["rows"])
	probeCount := 0
	if len(rows) > 0 && asString(rows[0]["phase"]) == "probe" {
		probeCount = 2
	}
	phases := make([]string, 0, probeCount+int(warmups)+len(requests))
	for range probeCount {
		phases = append(phases, "probe")
	}
	for range int(warmups) {
		phases = append(phases, "warmup")
	}
	for range len(requests) {
		phases = append(phases, "formal")
	}
	if len(requests) == 0 || len(rows) != len(phases) {
		return []string{"cache_history_incomplete"}
	}
	reasons := map[string]struct{}{}
	seenIDs := map[string]bool{}
	ambiguousID := false
	for i, row := range rows {
		phase, expected := phases[i], policy == "enabled" && i != 0
		ord, okOrd := strictInt(row["ordinal"])
		reqReuse, okBool := row["requested_reuse"].(bool)
		if !okOrd || ord != int64(i+1) || asString(row["phase"]) != phase ||
			asString(row["execution_state"]) != "completed" || !okBool || reqReuse != expected ||
			row["missing_reason"] != nil || asString(row["source"]) != timing.Definition {
			reasons["cache_history_unknown_or_inconsistent"] = struct{}{}
		}
		c0, ok0 := row["cached_prompt_tokens"], IsNonNegInt(row["cached_prompt_tokens"], math.MaxInt64)
		ok1 := IsNonNegInt(row["processed_prompt_tokens"], math.MaxInt64)
		if !ok0 || !ok1 {
			reasons["cache_counts_missing"] = struct{}{}
		} else if !expected {
			if n0, _ := strictInt(c0); n0 != 0 {
				reasons["cache_reuse_contradicts_request"] = struct{}{}
			}
		}
		if phase == "formal" {
			req := requests[i-probeCount-int(warmups)]
			if asString(req["execution_state"]) != "completed" ||
				!deepEqualJSON(row["request_id"], req["request_id"]) ||
				!deepEqualJSON(row["case_id"], req["case_id"]) {
				reasons["cache_formal_history_mismatch"] = struct{}{}
			}
		}
		rid, okRID := row["request_id"].(string)
		if !okRID || rid == "" || seenIDs[rid] {
			ambiguousID = true
		} else {
			seenIDs[rid] = true
		}
	}
	if ambiguousID {
		reasons["cache_request_identity_ambiguous"] = struct{}{}
	}
	return sortedKeys(reasons)
}
