package reporting

import (
	"slices"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var (
	nativeToolCatalogue = map[string]string{"alpha": "北京", "beta": "上海"}
	nativeToolStates    = []string{"completed", "failed", "cancelled", "not_executed"}
	nativeToolRateKeys  = []string{"selection", "arguments", "execution", "final_answer", "all_pass"}
	nativeToolsReqKeys  = []string{
		"schema_version", "definition", "cases", "timeout_seconds", "max_calls", "max_rounds", "track",
	}
	nativeCaseKeys = map[string]bool{
		"case_id": true, "prompt": true, "expected_tool": true, "expected_arguments": true, "expected_final": true,
	}
)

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
			n, nOk := strictInt(v)
			if !nOk || n < -1_000_000 || n > 1_000_000 {
				return &evidence.ContractError{Field: field + "." + k, Reason: "violates bounds"}
			}
		}
		return nil
	case "lookup":
		if len(m) != 1 {
			return &evidence.ContractError{Field: field, Reason: "invalid arguments"}
		}
		key, ok := m["key"].(string)
		if !ok || (key != "alpha" && key != "beta") {
			return &evidence.ContractError{Field: field + ".key", Reason: "unsupported enum value"}
		}
		return nil
	default:
		return evidence.NewEvidenceError("tool_not_allowlisted")
	}
}

func callToolMock(name string, args any) (any, error) {
	if name != "add" && name != "lookup" {
		return nil, evidence.NewEvidenceError("tool_not_allowlisted")
	}
	if err := validateNativeToolArgs(name, args, "tool.arguments"); err != nil {
		return nil, err
	}
	m := args.(map[string]any)
	if name == "add" {
		a, _ := strictInt(m["a"])
		b, _ := strictInt(m["b"])
		return a + b, nil
	}
	return nativeToolCatalogue[m["key"].(string)], nil
}

func validateNativeToolsSpec(spec map[string]any) ([]map[string]any, error) {
	if spec == nil {
		return nil, &evidence.ContractError{Field: "native_tools", Reason: "invalid type or non-finite number"}
	}
	for _, k := range nativeToolsReqKeys {
		if _, ok := spec[k]; !ok {
			return nil, &evidence.ContractError{Field: "native_tools." + k, Reason: "required field missing"}
		}
	}
	for k := range spec {
		if !slices.Contains(nativeToolsReqKeys, k) && k != "content_review_sha256" {
			return nil, &evidence.ContractError{Field: "native_tools." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt(spec["schema_version"]); !ok || sv != evidence.SchemaVersion {
		return nil, &evidence.ContractError{Field: "native_tools.schema_version", Reason: "must equal the fixed contract value"}
	}
	if spec["definition"] != "native_tools.v1" {
		return nil, &evidence.ContractError{Field: "native_tools.definition", Reason: "unsupported enum value"}
	}
	if t, ok := strictFiniteFloat(spec["timeout_seconds"]); !ok || t <= 0 {
		return nil, &evidence.ContractError{Field: "native_tools.timeout_seconds", Reason: "violates exclusiveMinimum"}
	}
	maxCalls, okMC := strictPosInt(spec["max_calls"])
	maxRounds, okMR := strictPosInt(spec["max_rounds"])
	if !okMC || !okMR {
		return nil, &evidence.ContractError{Field: "native_tools", Reason: "invalid budget"}
	}
	track, _ := spec["track"].(string)
	if track != "capability_diagnostic" && track != "reviewed_formal" {
		return nil, &evidence.ContractError{Field: "native_tools.track", Reason: "unsupported enum value"}
	}
	if rawRev, hasRev := spec["content_review_sha256"]; hasRev && !isExtHex64(rawRev) {
		return nil, &evidence.ContractError{Field: "native_tools.content_review_sha256", Reason: "invalid format"}
	}
	cases, okCases := strictMapSlice(spec["cases"])
	if !okCases || len(cases) == 0 {
		return nil, &evidence.ContractError{Field: "native_tools.cases", Reason: "too few items"}
	}
	for _, c := range cases {
		if len(c) != len(nativeCaseKeys) {
			return nil, &evidence.ContractError{Field: "native_tools.cases", Reason: "invalid case fields"}
		}
		for k := range c {
			if !nativeCaseKeys[k] {
				return nil, &evidence.ContractError{Field: "native_tools.cases." + k, Reason: "unknown field"}
			}
		}
		et, _ := c["expected_tool"].(string)
		if !isExtIdentifier(c["case_id"]) || !isExtLabel(c["prompt"]) || !isExtLabel(c["expected_final"]) ||
			(et != "add" && et != "lookup") {
			return nil, &evidence.ContractError{Field: "native_tools.cases", Reason: "invalid case"}
		}
		errAdd := validateNativeToolArgs("add", c["expected_arguments"], "native_tools.cases.expected_arguments")
		errLook := validateNativeToolArgs("lookup", c["expected_arguments"], "native_tools.cases.expected_arguments")
		if (errAdd == nil) == (errLook == nil) {
			return nil, &evidence.ContractError{Field: "native_tools.cases.expected_arguments", Reason: "does not match the allowed types or variants"}
		}
	}
	if maxCalls > 8 || maxRounds > 9 || len(cases) > 128 {
		return nil, &evidence.ContractError{Field: "native_tools", Reason: "bounded chain budget exceeded"}
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		cid := asString(c["case_id"])
		if seen[cid] {
			return nil, &evidence.ContractError{Field: "native_tools.cases", Reason: "duplicate case"}
		}
		seen[cid] = true
		if err := validateNativeToolArgs(asString(c["expected_tool"]), c["expected_arguments"], "native_tools.arguments"); err != nil {
			return nil, err
		}
	}
	if track == "reviewed_formal" {
		dig, err := canonicalDigest(spec["cases"])
		if err != nil || spec["content_review_sha256"] != dig {
			return nil, evidence.NewEvidenceError("tool_formal_content_review_binding_missing")
		}
	}
	return cases, nil
}

func parseToolReply(reply any) (map[string]any, string, error) {
	r, ok := reply.(map[string]any)
	if !ok || r == nil {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choices")
	}
	choices, okChoices := anySlice(r["choices"])
	if !okChoices || len(choices) != 1 {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choices")
	}
	choice, okChoice := choices[0].(map[string]any)
	if !okChoice || choice == nil {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choices")
	}
	if idx, okIdx := strictInt(choice["index"]); !okIdx || idx != 0 {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choice_index")
	}
	msg, okMsg := choice["message"].(map[string]any)
	if !okMsg || msg == nil || msg["role"] != "assistant" {
		return nil, "", evidence.NewEvidenceError("tool_assistant_message_missing")
	}
	content := msg["content"]
	_, contentIsStr := content.(string)
	if content != nil && !contentIsStr {
		return nil, "", evidence.NewEvidenceError("tool_content_invalid")
	}
	calls := []any{}
	if rawCalls, hasCalls := msg["tool_calls"]; hasCalls {
		var okCalls bool
		calls, okCalls = anySlice(rawCalls)
		if !okCalls {
			return nil, "", evidence.NewEvidenceError("tool_calls_invalid")
		}
	}
	for _, rawCall := range calls {
		c, okC := rawCall.(map[string]any)
		if !okC || c == nil || asMap(c["function"]) == nil {
			return nil, "", evidence.NewEvidenceError("tool_call_shape_invalid")
		}
	}
	reason, _ := choice["finish_reason"].(string)
	if !((reason == "tool_calls" && len(calls) > 0) || (reason == "stop" && len(calls) == 0 && contentIsStr)) {
		return nil, "", evidence.NewEvidenceError("tool_finish_semantics_invalid")
	}
	if rawUsage := r["usage"]; rawUsage != nil {
		usage, okU := rawUsage.(map[string]any)
		if !okU {
			return nil, "", evidence.NewEvidenceError("tool_usage_invalid")
		}
		if _, okP := strictNonNegInt(usage["prompt_tokens"]); !okP {
			return nil, "", evidence.NewEvidenceError("tool_usage_invalid")
		}
		if _, okC := strictNonNegInt(usage["completion_tokens"]); !okC {
			return nil, "", evidence.NewEvidenceError("tool_usage_invalid")
		}
	}
	return msg, reason, nil
}

func scoreToolCase(caseDoc, row map[string]any) (map[string]any, error) {
	expected := caseDoc["expected_arguments"]
	expectedTool := asString(caseDoc["expected_tool"])
	replies, okRep := anySlice(row["replies"])
	if !okRep {
		return nil, evidence.NewEvidenceError("tool_invalid_choices")
	}
	var calls []map[string]any
	var lastMsg map[string]any
	for _, rep := range replies {
		msg, _, err := parseToolReply(rep)
		if err != nil {
			return nil, err
		}
		lastMsg = msg
		if rawCalls, exists := msg["tool_calls"]; exists {
			if sl, sOk := strictMapSlice(rawCalls); sOk {
				calls = append(calls, sl...)
			}
		}
	}
	selection := len(calls) == 1 && asString(asMap(calls[0]["function"])["name"]) == expectedTool
	arguments, execution := false, false
	if selection {
		fn := asMap(calls[0]["function"])
		if argStr, okStr := fn["arguments"].(string); okStr {
			if parsed, pErr := canonicaljson.ParseStrict([]byte(argStr)); pErr == nil {
				if _, mErr := callToolMock(expectedTool, parsed); mErr == nil {
					arguments = canonicalEqual(parsed, expected)
					if callID, hasID := calls[0]["id"]; hasID {
						if expRes, rErr := callToolMock(expectedTool, expected); rErr == nil {
							wantExec := []map[string]any{{
								"tool_call_id": callID,
								"name":         expectedTool,
								"arguments":    expected,
								"result":       expRes,
							}}
							execution = evidence.ValuesEqual(row["executions"], wantExec)
						}
					}
				}
			}
		}
	}
	final := row["state"] == "completed" && lastMsg != nil && lastMsg["content"] == caseDoc["expected_final"]
	return map[string]any{
		"selection":    selection,
		"arguments":    arguments,
		"execution":    execution,
		"final_answer": final,
		"all_pass":     selection && arguments && execution && final,
	}, nil
}

// ReduceNativeTools validates and reduces a native_tools.v1 packet,
// matching cli/src/inferyard/extensions/native_tools.py:reduce_tools.
func ReduceNativeTools(spec map[string]any, rows []map[string]any, evidenceKind string) (map[string]any, error) {
	cases, err := validateNativeToolsSpec(spec)
	if err != nil {
		return nil, err
	}
	if (evidenceKind != "fixture" && evidenceKind != "live") || len(rows) != len(cases) {
		return nil, evidence.NewEvidenceError("tool_denominator_or_kind_invalid")
	}
	for i, row := range rows {
		if row == nil || !evidence.ValuesEqual(row["case_id"], cases[i]["case_id"]) {
			return nil, evidence.NewEvidenceError("tool_denominator_or_kind_invalid")
		}
	}
	completed := 0
	allCompleted := true
	anyAllPass := false
	passCounts := map[string]int{}
	for i, row := range rows {
		state, okS := row["state"].(string)
		if !okS || !slices.Contains(nativeToolStates, state) {
			return nil, evidence.NewEvidenceError("tool_terminal_invalid")
		}
		scored, err := scoreToolCase(cases[i], row)
		if err != nil {
			return nil, err
		}
		if !evidence.ValuesEqual(row["checks"], scored) {
			return nil, evidence.NewEvidenceError("tool_checks_do_not_replay")
		}
		if state == "completed" {
			completed++
		} else {
			allCompleted = false
		}
		for _, k := range nativeToolRateKeys {
			if asBool(scored[k]) {
				passCounts[k]++
			}
		}
		if asBool(scored["all_pass"]) {
			anyAllPass = true
		}
	}
	rates := make(map[string]any, len(nativeToolRateKeys))
	for _, k := range nativeToolRateKeys {
		rates[k] = float64(passCounts[k]) / float64(len(rows))
	}
	return map[string]any{
		"definition":         spec["definition"],
		"evidence_kind":      evidenceKind,
		"planned":            len(rows),
		"completed":          completed,
		"rates":              rates,
		"hardware_qualified": evidenceKind == "live" && allCompleted && anyAllPass,
		"track":              spec["track"],
		"limitations":        []string{"deterministic_mock_functions_only", "not_real_world_agent_tasks"},
	}, nil
}
