package analysis

import (
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func validateWorkloadInputs(workload, config, bundle map[string]any, expProfile string) error {
	adapter := asString(asMap(config["engine"])["adapter"])
	proto := asMap(workload["protocol"])
	if (adapter == "kvmem" || adapter == "ninfer") && (asString(workload["purpose"]) != "quality" || asString(proto["kind"]) != "fixed") {
		return &ContractError{Field: "workload", Reason: "lab adapters currently support fixed serial quality text"}
	}
	if err := validateFixedOutputInputs(workload, config, bundle); err != nil {
		return err
	}
	if err := evidence.ValidateCacheInputs(workload, config); err != nil {
		return err
	}
	if err := validatePositionCasesInputs(workload, bundle); err != nil {
		return err
	}
	if asMap(config["bundle"])["version"] != bundle["version"] {
		return &ContractError{Field: "experiment.workloads.bundle", Reason: "config and bundle version differ"}
	}
	caseSet := map[string]bool{}
	for _, c := range asMapSlice(bundle["cases"]) {
		caseSet[asString(c["case_id"])] = true
	}
	for _, cid := range stringSlice(proto["case_ids"]) {
		if !caseSet[cid] {
			return &ContractError{Field: "experiment.workloads.protocol.case_ids", Reason: "case absent from bundle"}
		}
	}
	outBudget, _ := strictInt(workload["output_budget_tokens"])
	maxTok, _ := strictInt(asMap(config["generation"])["max_tokens"])
	if outBudget != maxTok {
		return &ContractError{Field: "experiment.workloads.output_budget_tokens", Reason: "differs from config"}
	}
	inTarget, _ := strictInt(workload["input_target_tokens"])
	inTol, _ := strictInt(workload["input_tolerance_tokens"])
	ctxSize, _ := strictInt(asMap(config["conditions"])["context_size"])
	if inTarget+inTol+outBudget > ctxSize {
		return &ContractError{Field: "experiment.workloads", Reason: "declared context budget exceeded"}
	}
	wTimeout, _ := strictFiniteFloat(workload["timeout_seconds"])
	cTimeout, _ := strictFiniteFloat(asMap(config["execution"])["timeout_seconds"])
	if wTimeout != cTimeout {
		return &ContractError{Field: "experiment.workloads.timeout_seconds", Reason: "differs from config"}
	}
	if asString(workload["purpose"]) == "quality" && asString(bundle["task_protocol"]) == "performance" {
		return &ContractError{Field: "experiment.workloads.purpose", Reason: "performance corpus has no quality"}
	}
	if expProfile != "" && expProfile != "context-speed.v1" {
		return &ContractError{Field: "context_speed.profile", Reason: "unknown_profile"}
	}
	return nil
}

func validateFixedOutputInputs(workload, config, bundle map[string]any) error {
	if !FixedOutputEnabled(workload) {
		return nil
	}
	adapter := asString(asMap(config["engine"])["adapter"])
	if adapter == "kvmem" || adapter == "ninfer" {
		return &ContractError{Field: "output_mode", Reason: "lab adapters support natural serial text only"}
	}
	if asString(workload["purpose"]) != "performance" || asString(asMap(workload["protocol"])["kind"]) != "fixed" {
		return &ContractError{Field: "output_mode", Reason: "strict output requires fixed performance workload"}
	}
	if stop, ok := toAnySlice(asMap(config["generation"])["stop"]); ok && len(stop) > 0 {
		return &ContractError{Field: "output_mode", Reason: "strict output requires empty explicit stop sequences"}
	}
	selected := map[string]bool{}
	for _, cid := range stringSlice(asMap(workload["protocol"])["case_ids"]) {
		selected[cid] = true
	}
	outBudget, _ := strictInt(workload["output_budget_tokens"])
	for _, c := range asMapSlice(bundle["cases"]) {
		if !selected[asString(c["case_id"])] {
			continue
		}
		if asString(c["category"]) != "performance" {
			return &ContractError{Field: "output_mode", Reason: "requires performance cases with consistent target"}
		}
		if rawTarget := asMap(c["rules"])["output_target_tokens"]; rawTarget != nil {
			if t, ok := strictInt(rawTarget); !ok || t != outBudget {
				return &ContractError{Field: "output_mode", Reason: "requires performance cases with consistent target"}
			}
		}
	}
	return nil
}

func validatePositionCasesInputs(workload, bundle map[string]any) error {
	records := asMapSlice(workload["position_cases"])
	if asString(workload["purpose"]) != "position" {
		if len(records) > 0 {
			return &ContractError{Field: "position_cases", Reason: "requires position purpose"}
		}
		return nil
	}
	selected := stringSlice(asMap(workload["protocol"])["case_ids"])
	if len(records) != len(selected) {
		return &ContractError{Field: "position_cases", Reason: "must cover each frozen case exactly once"}
	}
	casesByID := map[string]map[string]any{}
	for _, c := range asMapSlice(bundle["cases"]) {
		casesByID[asString(c["case_id"])] = c
	}
	seen := map[string]bool{}
	families := map[string]string{}
	for _, rec := range records {
		cid := asString(rec["case_id"])
		seen[cid] = true
		c := casesByID[cid]
		if c == nil || asString(c["category"]) == "performance" || asString(c["category"]) == "svg" {
			return &ContractError{Field: "position_cases", Reason: "requires a quality-scored case"}
		}
		prompt := asString(c["prompt"])
		runes := []rune(prompt)
		start, _ := strictInt(rec["body_start"])
		end, _ := strictInt(rec["body_end"])
		if evidence.SHA256Bytes([]byte(prompt)) != asString(rec["prompt_sha256"]) {
			return &ContractError{Field: "position_cases.prompt_sha256", Reason: "differs from frozen text"}
		}
		if start < 0 || start >= end || int(end) > len(runes) {
			return &ContractError{Field: "position_cases.body", Reason: "invalid character bounds"}
		}
		spans := asMapSlice(rec["evidence_spans"])
		wantSpans := 2
		if asString(rec["task_kind"]) == "retrieval" {
			wantSpans = 1
		}
		if len(spans) != wantSpans {
			return &ContractError{Field: "position_cases.evidence_spans", Reason: "wrong evidence count"}
		}
		prev := start
		spanSHAs := make([]string, len(spans))
		for i, sp := range spans {
			s, _ := strictInt(sp["start"])
			e, _ := strictInt(sp["end"])
			if s < prev || s >= e || e > end {
				return &ContractError{Field: "position_cases.evidence_spans", Reason: "unordered or overlapping spans"}
			}
			if evidence.SHA256Bytes([]byte(string(runes[s:e]))) != asString(sp["sha256"]) {
				return &ContractError{Field: "position_cases.evidence_spans", Reason: "evidence text hash mismatch"}
			}
			spanSHAs[i] = asString(sp["sha256"])
			prev = e
		}
		sigBytes, err := canonicaljson.MarshalCompact(map[string]any{
			"category": c["category"], "rules": c["rules"], "reference_answer": asString(c["reference_answer"]),
			"answer_policy": bundle["answer_policy"], "prefix": string(runes[:start]), "suffix": string(runes[end:]),
			"kind": rec["task_kind"], "evidence": spanSHAs,
		})
		if err != nil {
			return &ContractError{Field: "position_cases", Reason: "invalid family signature"}
		}
		fid := asString(rec["family_id"])
		if existing, ok := families[fid]; ok && existing != string(sigBytes) {
			return &ContractError{Field: "position_cases.family_id", Reason: "family changes evidence or scoring rules"}
		}
		families[fid] = string(sigBytes)
	}
	for _, cid := range selected {
		if !seen[cid] {
			return &ContractError{Field: "position_cases", Reason: "must cover each frozen case exactly once"}
		}
	}
	return nil
}
