package config

import (
	"bytes"
	"regexp"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var revisionRe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func validatePositionCases(workload, bundle map[string]any) (map[string][]byte, error) {
	records, _ := asSlice(workload["position_cases"])
	if workload["purpose"] != "position" {
		if len(records) > 0 {
			return nil, &evidence.ContractError{Field: "position_cases", Reason: "requires position purpose"}
		}
		return map[string][]byte{}, nil
	}
	proto, _ := asMap(workload["protocol"])
	selected, _ := stringSlice(proto["case_ids"])
	selSet := make(map[string]bool, len(selected))
	for _, id := range selected {
		selSet[id] = true
	}
	recSet := make(map[string]bool, len(records))
	for _, rr := range records {
		if rm, ok := asMap(rr); ok {
			recSet[stringVal(rm["case_id"])] = true
		}
	}
	if len(records) != len(selected) || len(recSet) != len(selSet) {
		return nil, &evidence.ContractError{Field: "position_cases", Reason: "must cover each frozen case exactly once"}
	}
	for id := range recSet {
		if !selSet[id] {
			return nil, &evidence.ContractError{Field: "position_cases", Reason: "must cover each frozen case exactly once"}
		}
	}
	caseMap := map[string]map[string]any{}
	rawCases, _ := asSlice(bundle["cases"])
	for _, rc := range rawCases {
		if cm, ok := asMap(rc); ok {
			caseMap[stringVal(cm["case_id"])] = cm
		}
	}
	families := map[string][]byte{}
	for _, rr := range records {
		rec, _ := asMap(rr)
		cm := caseMap[stringVal(rec["case_id"])]
		if cm == nil {
			return nil, &evidence.ContractError{Field: "position_cases", Reason: "must cover each frozen case exactly once"}
		}
		cat := stringVal(cm["category"])
		if cat == "performance" || cat == "svg" {
			return nil, &evidence.ContractError{Field: "position_cases", Reason: "requires a quality-scored case"}
		}
		prompt := stringVal(cm["prompt"])
		if evidence.SHA256Bytes([]byte(prompt)) != stringVal(rec["prompt_sha256"]) {
			return nil, &evidence.ContractError{Field: "position_cases.prompt_sha256", Reason: "differs from frozen text"}
		}
		runes := []rune(prompt)
		start, _ := asInt64(rec["body_start"])
		end, _ := asInt64(rec["body_end"])
		if start < 0 || start >= end || end > int64(len(runes)) {
			return nil, &evidence.ContractError{Field: "position_cases.body", Reason: "invalid character bounds"}
		}
		spans, _ := asSlice(rec["evidence_spans"])
		wantSpans := 2
		if rec["task_kind"] == "retrieval" {
			wantSpans = 1
		}
		if len(spans) != wantSpans {
			return nil, &evidence.ContractError{Field: "position_cases.evidence_spans", Reason: "wrong evidence count"}
		}
		prev := start
		evHashes := make([]any, 0, len(spans))
		for _, rs := range spans {
			sp, _ := asMap(rs)
			sStart, _ := asInt64(sp["start"])
			sEnd, _ := asInt64(sp["end"])
			if sStart < prev || sStart >= sEnd || sEnd > end {
				return nil, &evidence.ContractError{Field: "position_cases.evidence_spans", Reason: "unordered or overlapping spans"}
			}
			sliceBytes := []byte(string(runes[sStart:sEnd]))
			if evidence.SHA256Bytes(sliceBytes) != stringVal(sp["sha256"]) {
				return nil, &evidence.ContractError{Field: "position_cases.evidence_spans", Reason: "evidence text hash mismatch"}
			}
			prev = sEnd
			evHashes = append(evHashes, sp["sha256"])
		}
		refAnswer := ""
		if ra, ok := cm["reference_answer"].(string); ok {
			refAnswer = ra
		}
		sig, err := canonicaljson.MarshalCompact(map[string]any{
			"category":         cat,
			"rules":            cm["rules"],
			"reference_answer": refAnswer,
			"answer_policy":    bundle["answer_policy"],
			"prefix":           string(runes[:start]),
			"suffix":           string(runes[end:]),
			"kind":             rec["task_kind"],
			"evidence":         evHashes,
		})
		if err != nil {
			return nil, err
		}
		fid := stringVal(rec["family_id"])
		if existing, exists := families[fid]; exists {
			if !bytes.Equal(existing, sig) {
				return nil, &evidence.ContractError{Field: "position_cases.family_id", Reason: "family changes evidence or scoring rules"}
			}
		} else {
			families[fid] = sig
		}
	}
	return families, nil
}

func registerPositionFamilies(workload, bundle map[string]any, families map[string][]byte) error {
	fams, err := validatePositionCases(workload, bundle)
	if err != nil {
		return err
	}
	for fid, sig := range fams {
		if existing, exists := families[fid]; exists {
			if !bytes.Equal(existing, sig) {
				return &evidence.ContractError{Field: "position_cases.family_id", Reason: "family changes question, evidence or scoring across workloads"}
			}
		} else {
			families[fid] = sig
		}
	}
	return nil
}

func validateLineage(workload, cfg map[string]any) error {
	if err := validateLineageRecords(workload); err != nil {
		return err
	}
	lineageRaw, exists := workload["model_lineage"]
	if !exists || lineageRaw == nil {
		return nil
	}
	lineage, _ := asMap(lineageRaw)
	model, _ := asMap(cfg["model"])
	if lineage["packing"] != model["packing"] {
		return &evidence.ContractError{Field: "experiment.workloads.model_lineage", Reason: "output differs from config"}
	}
	if sha, hasSHA := model["sha256"]; hasSHA && lineage["output_sha256"] != sha {
		return &evidence.ContractError{Field: "experiment.workloads.model_lineage", Reason: "output differs from config"}
	}
	arts, _ := asSlice(lineage["base_artifacts"])
	seen := make(map[string]bool, len(arts))
	for _, ra := range arts {
		am, _ := asMap(ra)
		name := stringVal(am["name"])
		if seen[name] {
			return &evidence.ContractError{Field: "experiment.workloads.model_lineage", Reason: "duplicate base artifact name"}
		}
		seen[name] = true
	}
	return nil
}

func validateLineageRecords(workload map[string]any) error {
	const recPath = "experiment.workloads.model_lineage_records"
	rawRecs, exists := workload["model_lineage_records"]
	if !exists || rawRecs == nil {
		return nil
	}
	lineage, hasLineage := asMap(workload["model_lineage"])
	if !hasLineage {
		return &evidence.ContractError{Field: recPath, Reason: "receipts require lineage declaration"}
	}
	recs, _ := asMap(rawRecs)
	conv, err := parseLineageReceipt(recs["conversion"], true, recPath)
	if err != nil {
		return err
	}
	quant, err := parseLineageReceipt(recs["quantization"], false, recPath)
	if err != nil {
		return err
	}
	for _, k := range []string{"base_repo", "base_revision", "tokenizer_sha256"} {
		if conv[k] != lineage[k] {
			return &evidence.ContractError{Field: recPath, Reason: "conversion source differs from declaration"}
		}
	}
	if !sameArtifactList(conv["base_artifacts"], lineage["base_artifacts"]) {
		return &evidence.ContractError{Field: recPath, Reason: "conversion artifacts differ from declaration"}
	}
	for _, pair := range []struct {
		stage string
		rec   map[string]any
	}{{"conversion", conv}, {"quantization", quant}} {
		for _, f := range []string{"tool_sha256", "recipe_sha256"} {
			if pair.rec[f] != lineage[pair.stage+"_"+f] {
				return &evidence.ContractError{Field: recPath, Reason: "tool or recipe differs from declaration"}
			}
		}
	}
	if quant["input_sha256"] != conv["output_sha256"] {
		return &evidence.ContractError{Field: recPath, Reason: "conversion and quantization chain broken"}
	}
	if quant["output_sha256"] != lineage["output_sha256"] || quant["packing"] != lineage["packing"] {
		return &evidence.ContractError{Field: recPath, Reason: "quantized output differs from declaration"}
	}
	return nil
}

func parseLineageReceipt(raw any, isConversion bool, recPath string) (map[string]any, error) {
	rm, ok := asMap(raw)
	if !ok {
		return nil, &evidence.ContractError{Field: recPath, Reason: "invalid receipt JSON"}
	}
	text := stringVal(rm["text"])
	if evidence.SHA256Bytes([]byte(text)) != stringVal(rm["sha256"]) {
		return nil, &evidence.ContractError{Field: recPath, Reason: "record bytes differ from hash"}
	}
	parsed, err := canonicaljson.ParseStrict([]byte(text))
	if err != nil {
		return nil, &evidence.ContractError{Field: recPath, Reason: "invalid receipt JSON"}
	}
	rec, ok := asMap(parsed)
	if !ok {
		return nil, &evidence.ContractError{Field: recPath, Reason: "invalid type or non-finite number"}
	}
	if isConversion {
		if err := validateConversionReceipt(rec, recPath); err != nil {
			return nil, err
		}
	} else {
		if err := validateQuantizationReceipt(rec, recPath); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

func validateConversionReceipt(rec map[string]any, p string) error {
	keys := []string{"definition", "base_repo", "base_revision", "base_artifacts", "tokenizer_sha256", "tool_sha256", "recipe_sha256", "output_sha256", "exit_code"}
	if !hasExactKeys(rec, keys) {
		return &evidence.ContractError{Field: p, Reason: "invalid receipt schema"}
	}
	ec, ecOk := asInt64(rec["exit_code"])
	arts, aOk := asSlice(rec["base_artifacts"])
	if rec["definition"] != "conversion_receipt.v1" || stringVal(rec["base_repo"]) == "" ||
		!revisionRe.MatchString(stringVal(rec["base_revision"])) || !aOk || len(arts) == 0 ||
		!isHex64(rec["tokenizer_sha256"]) || !isHex64(rec["tool_sha256"]) ||
		!isHex64(rec["recipe_sha256"]) || !isHex64(rec["output_sha256"]) ||
		!ecOk || !isStrictInt(rec["exit_code"]) || ec != 0 {
		return &evidence.ContractError{Field: p, Reason: "invalid receipt schema"}
	}
	for _, ra := range arts {
		am, ok := asMap(ra)
		if !ok || !hasExactKeys(am, []string{"name", "sha256"}) || stringVal(am["name"]) == "" || !isHex64(am["sha256"]) {
			return &evidence.ContractError{Field: p, Reason: "invalid receipt schema"}
		}
	}
	return nil
}

func validateQuantizationReceipt(rec map[string]any, p string) error {
	keys := []string{"definition", "input_sha256", "tool_sha256", "recipe_sha256", "output_sha256", "packing", "exit_code"}
	if !hasExactKeys(rec, keys) {
		return &evidence.ContractError{Field: p, Reason: "invalid receipt schema"}
	}
	ec, ecOk := asInt64(rec["exit_code"])
	if rec["definition"] != "quantization_receipt.v1" ||
		!isHex64(rec["input_sha256"]) || !isHex64(rec["tool_sha256"]) ||
		!isHex64(rec["recipe_sha256"]) || !isHex64(rec["output_sha256"]) ||
		stringVal(rec["packing"]) == "" || !ecOk || !isStrictInt(rec["exit_code"]) || ec != 0 {
		return &evidence.ContractError{Field: p, Reason: "invalid receipt schema"}
	}
	return nil
}

func sameArtifactList(rawA, rawB any) bool {
	slA, okA := asSlice(rawA)
	slB, okB := asSlice(rawB)
	if !okA || !okB || len(slA) != len(slB) {
		return false
	}
	mapA := make(map[string]string, len(slA))
	for _, item := range slA {
		m, ok := asMap(item)
		if !ok {
			return false
		}
		name := stringVal(m["name"])
		if _, dup := mapA[name]; dup {
			return false
		}
		mapA[name] = stringVal(m["sha256"])
	}
	for _, item := range slB {
		m, ok := asMap(item)
		if !ok {
			return false
		}
		sha, exists := mapA[stringVal(m["name"])]
		if !exists || sha != stringVal(m["sha256"]) {
			return false
		}
	}
	return true
}
