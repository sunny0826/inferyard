package reporting

import (
	"bytes"
	"fmt"
	"sync"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/schemas"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

var (
	studioSchemaOnce sync.Once
	studioSchema     *jsonschema.Schema
	studioSchemaErr  error
)

func compiledStudioReportSchema() (*jsonschema.Schema, error) {
	studioSchemaOnce.Do(func() {
		studioSchema, studioSchemaErr = schemas.Compile("studio_report")
	})
	return studioSchema, studioSchemaErr
}

func validateStudioReportDoc(doc map[string]any) error {
	if doc == nil {
		return &evidence.ContractError{Field: "studio_report", Reason: "must be object"}
	}
	if sv, ok := strictInt(doc["schema_version"]); !ok || sv != analysis.SchemaVersion {
		return &evidence.ContractError{Field: "studio_report.schema_version", Reason: "unsupported schema version"}
	}
	sch, err := compiledStudioReportSchema()
	if err != nil {
		return err
	}
	raw, err := canonicaljson.Marshal(doc, canonicaljson.Options{})
	if err != nil {
		return &evidence.ContractError{Field: "studio_report", Reason: "invalid type or non-finite number"}
	}
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return &evidence.ContractError{Field: "studio_report", Reason: "invalid JSON"}
	}
	if err := sch.Validate(parsed); err != nil {
		return &evidence.ContractError{Field: "studio_report", Reason: "schema validation failed: " + err.Error()}
	}
	return validateStudioReportSemantics(doc)
}

func validateStudioReportSemantics(doc map[string]any) error {
	runs := asMapSlice(doc["runs"])
	seenIDs := make(map[string]bool, len(runs))
	for idx, run := range runs {
		rid := asString(asMap(run["source"])["run_id"])
		if seenIDs[rid] {
			return &evidence.ContractError{Field: "studio_report.runs", Reason: "duplicate source run"}
		}
		seenIDs[rid] = true
		path := fmt.Sprintf("studio_report.runs[%d]", idx)
		if err := validateStudioRunSemantics(run, path); err != nil {
			return err
		}
	}
	return nil
}

func validateStudioRunSemantics(run map[string]any, path string) error {
	dash := asMap(run["dashboard"])
	cats := asMapSlice(dash["categories"])
	seenCat := make(map[string]bool, len(cats))
	var sumNum, sumDen, sumExcl int64
	for _, cat := range cats {
		cid := asString(cat["id"])
		if seenCat[cid] {
			return &evidence.ContractError{Field: path + ".categories", Reason: "duplicate category"}
		}
		seenCat[cid] = true
		r := asMap(cat["rate"])
		if v, ok := strictInt(r["numerator"]); ok {
			sumNum += v
		}
		if v, ok := strictInt(r["denominator"]); ok {
			sumDen += v
		}
		if v, ok := strictInt(r["excluded"]); ok {
			sumExcl += v
		}
	}
	qual := asMap(dash["quality"])
	qNum, _ := strictInt(qual["numerator"])
	qDen, _ := strictInt(qual["denominator"])
	qExcl, _ := strictInt(qual["excluded"])
	if qNum != sumNum || qDen != sumDen || qExcl != sumExcl || qNum > qDen {
		return &evidence.ContractError{Field: path + ".quality", Reason: "quality counts inconsistent"}
	}
	if (qual["reason"] == nil) != asBool(qual["complete"]) {
		return &evidence.ContractError{Field: path + ".quality.reason", Reason: "required exactly when incomplete"}
	}
	comp := asMap(asMap(run["summary"])["completion_rate"])
	cNum, _ := strictInt(comp["numerator"])
	cDen, _ := strictInt(comp["denominator"])
	if cNum > cDen {
		return &evidence.ContractError{Field: path + ".summary.completion_rate.numerator", Reason: "exceeds denominator"}
	}
	lat := asMap(dash["latency"])
	sc, _ := strictInt(lat["sample_count"])
	excl, _ := strictInt(lat["excluded"])
	if int(sc+excl) != len(asMapSlice(run["requests"])) {
		return &evidence.ContractError{Field: path + ".latency", Reason: "counts must cover every request"}
	}
	if err := validateOrderedQuantiles(lat, sc, path+".latency", false); err != nil {
		return err
	}
	for _, pair := range [][2]string{
		{"sampled_peak_rss_bytes", "sampled_peak_rss_reason"},
		{"sampled_minimum_available_bytes", "minimum_available_reason"},
	} {
		if (dash[pair[0]] == nil) != (dash[pair[1]] != nil) {
			return &evidence.ContractError{Field: path + "." + pair[1], Reason: "required exactly when value is missing"}
		}
	}
	_, hasGPU := dash["sampled_peak_gpu_memory_bytes"]
	_, hasGPUReason := dash["sampled_peak_gpu_memory_reason"]
	if hasGPU != hasGPUReason {
		return &evidence.ContractError{Field: path + ".sampled_peak_gpu_memory_bytes", Reason: "must appear with its reason"}
	}
	if hasGPU && (dash["sampled_peak_gpu_memory_bytes"] == nil) != (dash["sampled_peak_gpu_memory_reason"] != nil) {
		return &evidence.ContractError{Field: path + ".sampled_peak_gpu_memory_reason", Reason: "required exactly when value is missing"}
	}
	if tp := asMap(dash["throughput"]); tp != nil {
		for _, pair := range [][2]string{
			{"requests_per_second", "requests_per_second_reason"},
			{"output_tokens_per_second", "output_tokens_per_second_reason"},
			{"goodput_per_second", "goodput_per_second_reason"},
			{"decode_tokens_per_second", "decode_tokens_per_second_reason"},
		} {
			_, hasV := tp[pair[0]]
			_, hasR := tp[pair[1]]
			if hasV != hasR {
				return &evidence.ContractError{Field: path + ".throughput." + pair[0], Reason: "must appear with its reason"}
			}
			if hasV && (tp[pair[0]] == nil) != (tp[pair[1]] != nil) {
				return &evidence.ContractError{Field: path + ".throughput." + pair[1], Reason: "required exactly when value is missing"}
			}
		}
	}
	if iv := asMap(dash["output_block_intervals"]); iv != nil {
		cnt, _ := strictInt(iv["interval_count"])
		if err := validateOrderedQuantiles(iv, cnt, path+".output_block_intervals", true); err != nil {
			return err
		}
	}
	return validateStudioSVGOutputs(run, path)
}

func validateStudioSVGOutputs(run map[string]any, path string) error {
	for idx, item := range asMapSlice(run["svg_outputs"]) {
		ip := fmt.Sprintf("%s.svg_outputs[%d]", path, idx)
		status := asString(item["status"])
		svg := item["svg"]
		size, _ := strictInt(item["bytes"])
		if (status == "ok") != (svg != nil) {
			return &evidence.ContractError{Field: ip + ".svg", Reason: "required exactly when status is ok"}
		}
		switch status {
		case "ok":
			actual := int64(len(asString(svg)))
			if actual != size || actual > scoring.MaxSVGBytes {
				return &evidence.ContractError{Field: ip + ".bytes", Reason: "must match bounded UTF-8 SVG size"}
			}
		case "not_found":
			if size != 0 {
				return &evidence.ContractError{Field: ip + ".bytes", Reason: "not_found svg must have zero bytes"}
			}
		case "too_large":
			if size <= scoring.MaxSVGBytes {
				return &evidence.ContractError{Field: ip + ".bytes", Reason: "too_large svg must exceed limit"}
			}
		}
	}
	return nil
}

func validateOrderedQuantiles(m map[string]any, count int64, path string, checkReasons bool) error {
	if count == 0 {
		for _, k := range []string{"min", "p50", "p95", "max"} {
			if m[k] != nil {
				return &evidence.ContractError{Field: path, Reason: "empty samples require null quantiles"}
			}
		}
		if checkReasons && (m["reason"] == nil || m["p95_reason"] != "insufficient_samples") {
			return &evidence.ContractError{Field: path, Reason: "empty intervals require reasons"}
		}
		return nil
	}
	minF, okMin := strictFiniteFloat(m["min"])
	p50F, okP50 := strictFiniteFloat(m["p50"])
	maxF, okMax := strictFiniteFloat(m["max"])
	if !okMin || !okP50 || !okMax || minF > p50F || p50F > maxF {
		return &evidence.ContractError{Field: path, Reason: "invalid quantile bounds"}
	}
	if checkReasons && m["reason"] != nil {
		return &evidence.ContractError{Field: path + ".reason", Reason: "measured intervals have no reason"}
	}
	if count < 20 {
		if m["p95"] != nil || (checkReasons && m["p95_reason"] != "insufficient_samples") {
			return &evidence.ContractError{Field: path + ".p95", Reason: "requires null below twenty samples"}
		}
		return nil
	}
	p95F, okP95 := strictFiniteFloat(m["p95"])
	if !okP95 || p95F < p50F || p95F > maxF || (checkReasons && m["p95_reason"] != nil) {
		return &evidence.ContractError{Field: path + ".p95", Reason: "required and ordered from twenty samples"}
	}
	return nil
}
