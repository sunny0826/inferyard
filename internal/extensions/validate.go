package extensions

import (
	"slices"

	"inferyard/internal/evidence"
)

var (
	closedSpecKeys = map[string]bool{
		"schema_version": true, "definition": true, "case_ids": true,
		"concurrency": true, "server_slots": true, "timeout_seconds": true,
		"drain_timeout_seconds": true, "max_wall_seconds": true, "latency_limit_ms": true,
		"require_quality": true, "max_dispatch_delay_ns": true, "max_client_cpu_fraction": true,
	}
	nativeToolsReqKeys = []string{
		"schema_version", "definition", "cases", "timeout_seconds", "max_calls", "max_rounds", "track",
	}
	nativeCaseKeys = map[string]bool{
		"case_id": true, "prompt": true, "expected_tool": true, "expected_arguments": true, "expected_final": true,
	}
	totalControlV1Keys = map[string]bool{
		"schema_version": true, "definition": true, "case_ids": true,
		"tolerance_ratio": true, "max_wall_seconds": true, "max_guard_gap_ns": true,
		"tool_source_sha256": true, "config_sha256": true, "bundle_sha256": true,
		"guardian_policy_sha256": true,
	}
	totalControlV2Extra = []string{"trial_plan_path", "trial_plan_sha256", "trial_id"}
)

func validateExtensionSpec(spec map[string]any) error {
	if spec == nil {
		return evidence.NewEvidenceError("extension_definition_not_supported")
	}
	switch asString(spec["definition"]) {
	case "closed_concurrency.v1":
		return validateClosedSpec(spec)
	case "native_tools.v1":
		if err := validateNativeToolsSpec(spec); err != nil {
			return err
		}
		if asString(spec["track"]) != "capability_diagnostic" {
			return evidence.NewEvidenceError("formal_tool_scenarios_require_separate_reviewed_bundle")
		}
		return nil
	case "total_observer_control.v1", "total_observer_control.v2":
		return validateTotalControlSpec(spec)
	default:
		return evidence.NewEvidenceError("extension_definition_not_supported")
	}
}

func validateClosedSpec(spec map[string]any) error {
	if spec == nil {
		return &evidence.ContractError{Field: "closed_concurrency", Reason: "invalid type or non-finite number"}
	}
	for k := range closedSpecKeys {
		if _, ok := spec[k]; !ok {
			return &evidence.ContractError{Field: "closed_concurrency." + k, Reason: "required field missing"}
		}
	}
	for k := range spec {
		if !closedSpecKeys[k] {
			return &evidence.ContractError{Field: "closed_concurrency." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt64(spec["schema_version"]); !ok || sv != evidence.SchemaVersion {
		return &evidence.ContractError{Field: "closed_concurrency.schema_version", Reason: "must equal the fixed contract value"}
	}
	if spec["definition"] != "closed_concurrency.v1" {
		return &evidence.ContractError{Field: "closed_concurrency.definition", Reason: "unsupported enum value"}
	}
	caseIDs, okCases := toStringSlice(spec["case_ids"])
	if !okCases || len(caseIDs) == 0 {
		return &evidence.ContractError{Field: "closed_concurrency.case_ids", Reason: "too few items"}
	}
	seen := make(map[string]bool, len(caseIDs))
	for _, cid := range caseIDs {
		if !isIdentifier(cid) {
			return &evidence.ContractError{Field: "closed_concurrency.case_ids", Reason: "invalid format"}
		}
		if seen[cid] {
			return &evidence.ContractError{Field: "closed_concurrency.case_ids", Reason: "duplicate case"}
		}
		seen[cid] = true
	}
	conc, okConc := strictInt64(spec["concurrency"])
	slots, okSlots := strictInt64(spec["server_slots"])
	if !okConc || (conc != 1 && conc != 2 && conc != 4) {
		return &evidence.ContractError{Field: "closed_concurrency.concurrency", Reason: "unsupported enum value"}
	}
	if !okSlots || (slots != 1 && slots != 2 && slots != 4) {
		return &evidence.ContractError{Field: "closed_concurrency.server_slots", Reason: "unsupported enum value"}
	}
	for _, f := range []string{"timeout_seconds", "drain_timeout_seconds", "max_wall_seconds", "latency_limit_ms"} {
		if v, ok := strictFiniteFloat(spec[f]); !ok || v <= 0 {
			return &evidence.ContractError{Field: "closed_concurrency." + f, Reason: "violates exclusiveMinimum"}
		}
	}
	if _, ok := spec["require_quality"].(bool); !ok {
		return &evidence.ContractError{Field: "closed_concurrency.require_quality", Reason: "invalid type or non-finite number"}
	}
	if _, ok := strictPosInt(spec["max_dispatch_delay_ns"]); !ok {
		return &evidence.ContractError{Field: "closed_concurrency.max_dispatch_delay_ns", Reason: "violates minimum"}
	}
	if cpuFrac, ok := strictFiniteFloat(spec["max_client_cpu_fraction"]); !ok || cpuFrac <= 0 || cpuFrac > 1 {
		return &evidence.ContractError{Field: "closed_concurrency.max_client_cpu_fraction", Reason: "violates bounds"}
	}
	if conc > slots {
		return &evidence.ContractError{Field: "closed_concurrency.concurrency", Reason: "exceeds frozen server slots"}
	}
	return nil
}

func validateNativeToolArgs(name string, args any, field string) error {
	m, ok := args.(map[string]any)
	if !ok || m == nil {
		return &evidence.ContractError{Field: field, Reason: "invalid type or non-finite number"}
	}
	switch name {
	case "add":
		if len(m) != 2 {
			return &evidence.ContractError{Field: field, Reason: "invalid arguments"}
		}
		for _, k := range []string{"a", "b"} {
			v, exists := m[k]
			if !exists {
				return &evidence.ContractError{Field: field + "." + k, Reason: "required field missing"}
			}
			n, okN := strictInt64(v)
			if !okN || n < -1_000_000 || n > 1_000_000 {
				return &evidence.ContractError{Field: field + "." + k, Reason: "violates bounds"}
			}
		}
		return nil
	case "lookup":
		if len(m) != 1 {
			return &evidence.ContractError{Field: field, Reason: "invalid arguments"}
		}
		key, okK := m["key"].(string)
		if !okK || (key != "alpha" && key != "beta") {
			return &evidence.ContractError{Field: field + ".key", Reason: "unsupported enum value"}
		}
		return nil
	default:
		return evidence.NewEvidenceError("tool_not_allowlisted")
	}
}

func validateNativeToolsSpec(spec map[string]any) error {
	if spec == nil {
		return &evidence.ContractError{Field: "native_tools", Reason: "invalid type or non-finite number"}
	}
	for _, k := range nativeToolsReqKeys {
		if _, ok := spec[k]; !ok {
			return &evidence.ContractError{Field: "native_tools." + k, Reason: "required field missing"}
		}
	}
	for k := range spec {
		if !slices.Contains(nativeToolsReqKeys, k) && k != "content_review_sha256" {
			return &evidence.ContractError{Field: "native_tools." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt64(spec["schema_version"]); !ok || sv != evidence.SchemaVersion {
		return &evidence.ContractError{Field: "native_tools.schema_version", Reason: "must equal the fixed contract value"}
	}
	if spec["definition"] != "native_tools.v1" {
		return &evidence.ContractError{Field: "native_tools.definition", Reason: "unsupported enum value"}
	}
	if t, ok := strictFiniteFloat(spec["timeout_seconds"]); !ok || t <= 0 {
		return &evidence.ContractError{Field: "native_tools.timeout_seconds", Reason: "violates exclusiveMinimum"}
	}
	maxCalls, okMC := strictPosInt(spec["max_calls"])
	maxRounds, okMR := strictPosInt(spec["max_rounds"])
	if !okMC || !okMR {
		return &evidence.ContractError{Field: "native_tools", Reason: "invalid budget"}
	}
	track, _ := spec["track"].(string)
	if track != "capability_diagnostic" && track != "reviewed_formal" {
		return &evidence.ContractError{Field: "native_tools.track", Reason: "unsupported enum value"}
	}
	if rawRev, hasRev := spec["content_review_sha256"]; hasRev && !isHex64(rawRev) {
		return &evidence.ContractError{Field: "native_tools.content_review_sha256", Reason: "invalid format"}
	}
	cases, okCases := strictMapSlice(spec["cases"])
	if !okCases || len(cases) == 0 {
		return &evidence.ContractError{Field: "native_tools.cases", Reason: "too few items"}
	}
	if maxCalls > 8 || maxRounds > 9 || len(cases) > 128 {
		return &evidence.ContractError{Field: "native_tools", Reason: "bounded chain budget exceeded"}
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		if len(c) != len(nativeCaseKeys) {
			return &evidence.ContractError{Field: "native_tools.cases", Reason: "invalid case fields"}
		}
		for k := range c {
			if !nativeCaseKeys[k] {
				return &evidence.ContractError{Field: "native_tools.cases." + k, Reason: "unknown field"}
			}
		}
		et, _ := c["expected_tool"].(string)
		if !isIdentifier(c["case_id"]) || !isLabel(c["prompt"]) || !isLabel(c["expected_final"]) ||
			(et != "add" && et != "lookup") {
			return &evidence.ContractError{Field: "native_tools.cases", Reason: "invalid case"}
		}
		cid := asString(c["case_id"])
		if seen[cid] {
			return &evidence.ContractError{Field: "native_tools.cases", Reason: "duplicate case"}
		}
		seen[cid] = true
		if err := validateNativeToolArgs(et, c["expected_arguments"], "native_tools.arguments"); err != nil {
			return err
		}
	}
	if track == "reviewed_formal" {
		dig, err := canonicalDigest(spec["cases"])
		if err != nil || spec["content_review_sha256"] != dig {
			return evidence.NewEvidenceError("tool_formal_content_review_binding_missing")
		}
	}
	return nil
}
