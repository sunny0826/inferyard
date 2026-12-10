package evidence

import "inferyard/internal/contracts/canonicaljson"

var (
	labBudgetKeys    = []string{"input_tokens", "output_budget", "template_prompt_sha256", "source", "verification", "lab_token_budget"}
	labConditionKeys = []string{"context_size", "threads", "threads_batch", "slots", "cache_policy"}
)

// ParseLabParameterResponse validates a lab parameter or token-budget envelope response.
func ParseLabParameterResponse(raw []byte, binding map[string]any, keys []string, requestID string) (map[string]any, error) {
	val, err := loadLabStrict(raw, "lab_parameter_contract_invalid", maxLabResponseBytes)
	if err != nil {
		return nil, &PreflightError{Code: err.Error()}
	}
	m, ok := asMap(val)
	wantKeys := append([]string{"protocol", "server_instance_id"}, keys...)
	if !ok || !hasExactKeys(m, wantKeys) || m["protocol"] != LabProtocolVersion {
		return nil, &PreflightError{Code: "lab_parameter_contract_invalid"}
	}
	if m["server_instance_id"] != binding["server_instance_id"] {
		return nil, &PreflightError{Code: "lab_instance_mismatch"}
	}
	if requestID != "" && m["request_id"] != requestID {
		return nil, &PreflightError{Code: "lab_request_mismatch"}
	}
	return m, nil
}

// ValidateLabBudget verifies a /lab/v1/token-budget response against frozen config.
func ValidateLabBudget(val, config map[string]any) error {
	inTok, inOk := asNonNegInt(val["input_tokens"])
	ctxSize, ctxOk := asPosInt(val["context_size"])
	if !inOk || !ctxOk || !isHex(val["template_prompt_sha256"], 64) {
		return &PreflightError{Code: "lab_token_budget_invalid"}
	}
	cond, _ := asMap(config["conditions"])
	model, _ := asMap(config["model"])
	gen, _ := asMap(config["generation"])
	cfgCtx, _ := asInt64(cond["context_size"])
	maxTok, _ := asInt64(gen["max_tokens"])
	if ctxSize != cfgCtx || val["template_sha256"] != model["template_sha256"] {
		return &PreflightError{Code: "lab_token_budget_binding_mismatch"}
	}
	if inTok+maxTok > ctxSize {
		return &PreflightError{Code: "context_budget_exceeded"}
	}
	return nil
}

// EffectiveLabEvidence constructs the expected effective_parameters observation payload.
func EffectiveLabEvidence(val, config map[string]any) map[string]any {
	gen, _ := asMap(config["generation"])
	valGen, _ := asMap(val["generation"])
	params := map[string]any{}
	for k, requested := range gen {
		params[k] = map[string]any{
			"requested":    requested,
			"effective":    valGen[k],
			"source":       "/lab/v1/requests/ID/parameters",
			"verification": "verified",
		}
	}
	return map[string]any{
		"parameters":                   params,
		"template_count_matches_usage": true,
		"lab_parameters":               val,
		"stop":                         map[string]any{"value": gen["stop"], "source": "lab_parameters"},
		"reasoning":                    map[string]any{"value": gen["reasoning_mode"], "source": "lab_parameters"},
		"cache":                        map[string]any{"value": "disabled", "source": "lab_parameters"},
	}
}

func verifyLabParameters(
	trial *TrialEvidence, config, props map[string]any, events []map[string]any,
	bodies, usage map[string]map[string]any, manifestFiles map[string]any,
) error {
	successful := false
	var probes []map[string]any
	for _, e := range events {
		d, _ := asMap(e["data"])
		if e["event_type"] == "run_stopped" && (d["reason"] == "plan_finished" || d["reason"] == "check_only_no_formal_cases") {
			successful = true
		}
		if e["event_type"] == "request_finished" && e["phase"] == "probe" && d["execution_state"] == "completed" {
			probes = append(probes, e)
		}
	}
	sel, err := trial.Selection()
	if err != nil {
		return err
	}
	runDoc, err := trial.Run()
	if err != nil {
		return err
	}
	selected, _ := stringSliceField(sel, "case_ids")
	runKind, _ := runDoc["kind"].(string)
	_, budgets, err := ReadTokenBudgets(trial, config, selected, runKind)
	if err != nil {
		return err
	}
	if budgets == nil {
		if successful {
			return NewEvidenceError("lab_token_budget_evidence_missing")
		}
	} else {
		entries, _ := asSlice(budgets["entries"])
		gen, _ := asMap(config["generation"])
		for _, raw := range entries {
			eMap, _ := asMap(raw)
			rec, ok := asMap(eMap["budget"])
			if !ok || !hasExactKeys(rec, labBudgetKeys) {
				return NewEvidenceError("lab_token_budget_record_invalid")
			}
			ltbBytes, err := canonicaljson.MarshalCompact(rec["lab_token_budget"])
			if err != nil {
				return NewEvidenceError("lab_parameter_evidence_invalid")
			}
			val, err := ParseLabParameterResponse(ltbBytes, props, []string{"input_tokens", "context_size", "template_sha256", "template_prompt_sha256"}, "")
			if err != nil {
				return NewEvidenceError("lab_parameter_evidence_invalid")
			}
			if err := ValidateLabBudget(val, config); err != nil {
				return NewEvidenceError("lab_parameter_evidence_invalid")
			}
			expected := map[string]any{
				"input_tokens":           val["input_tokens"],
				"output_budget":          gen["max_tokens"],
				"template_prompt_sha256": val["template_prompt_sha256"],
				"source":                 "/lab/v1/token-budget",
				"verification":           "verified",
				"lab_token_budget":       val,
			}
			if !ValuesEqual(rec, expected) {
				return NewEvidenceError("lab_token_budget_evidence_mismatch")
			}
		}
	}
	if successful && runKind == "check" && len(probes) != 2 {
		return NewEvidenceError("lab_parameter_probes_missing")
	}
	for _, ev := range probes {
		reqID, _ := ev["request_id"].(string)
		body := bodies[reqID]
		stage := "ordinary"
		if body["stream"] == true {
			stage = "stream"
		}
		hasObs, err := trial.HasObservation("effective_parameters", stage, "")
		if err != nil {
			if IsEvidenceCode(err, "original_evidence_unsealed") {
				return NewEvidenceError("lab_parameter_evidence_unsealed")
			}
			return err
		}
		if !hasObs {
			if successful {
				return NewEvidenceError("lab_parameter_evidence_missing")
			}
			continue
		}
		if manifestFiles != nil {
			sealed, sErr := ObservationSealed(trial, "effective_parameters", stage, "", manifestFiles)
			if sErr != nil {
				return sErr
			}
			if !sealed {
				return NewEvidenceError("lab_parameter_evidence_unsealed")
			}
		}
		obs, err := trial.Observation("effective_parameters", stage, "")
		if err != nil {
			return err
		}
		lpBytes, err := canonicaljson.MarshalCompact(obs["lab_parameters"])
		if err != nil {
			return NewEvidenceError("lab_parameter_evidence_invalid")
		}
		labRID, _ := body["lab_request_id"].(string)
		val, err := ParseLabParameterResponse(lpBytes, props, []string{"request_id", "generation", "conditions", "auxiliary_routes"}, labRID)
		if err != nil {
			return NewEvidenceError("lab_parameter_evidence_invalid")
		}
		condCfg, _ := asMap(config["conditions"])
		expCond := map[string]any{}
		for _, k := range labConditionKeys {
			expCond[k] = condCfg[k]
		}
		expAux := map[string]any{"vision": false, "speculative": false, "ngram": false}
		if !ValuesEqual(val["generation"], config["generation"]) || !ValuesEqual(val["conditions"], expCond) || !ValuesEqual(val["auxiliary_routes"], expAux) {
			return NewEvidenceError("lab_parameter_evidence_invalid")
		}
		if !ValuesEqual(obs, EffectiveLabEvidence(val, config)) {
			return NewEvidenceError("lab_parameter_evidence_mismatch")
		}
		if budgets == nil {
			return NewEvidenceError("lab_template_usage_mismatch")
		}
		pb, err := ProbeTokenBudget(budgets)
		if err != nil || !ValuesEqual(usage[reqID]["prompt_tokens"], pb["input_tokens"]) {
			return NewEvidenceError("lab_template_usage_mismatch")
		}
	}
	return nil
}
