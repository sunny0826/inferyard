package analysis

import (
	"errors"
	"math"
	"regexp"

	"inferyard/internal/evidence"
)

var (
	sampleMacOSSourceRe = regexp.MustCompile(`^AppleSMC:T[pg][\x20-\x7e]{2}$`)
	validSamplePhases   = map[string]bool{
		"probe": true, "warmup": true, "baseline": true, "formal": true,
		"scoring": true, "residual": true, "finalizing": true,
	}
)

// ValidateSamples validates every memory/resource/sensor/gpu sample against schema & trial identity.
func ValidateSamples(samples []map[string]any, run map[string]any, clock string, hasClock bool) error {
	for i, sample := range samples {
		if err := evidence.RequireCore(sample, "sample"); err != nil {
			var ufe *evidence.UnsupportedFormatError
			if errors.As(err, &ufe) {
				return err
			}
			return evidence.NewEvidenceError("invalid_sample")
		}
		if err := validateSampleDocument(sample); err != nil {
			return evidence.NewEvidenceError("invalid_sample")
		}
		sv, svOK := strictInt(sample["schema_version"])
		seq, seqOK := strictInt(sample["seq"])
		if !svOK || sv != SchemaVersion || !seqOK || seq != int64(i+1) ||
			sample["run_id"] != run["run_id"] ||
			sample["trial_id"] != run["trial_id"] ||
			sample["experiment_id"] != run["experiment_id"] ||
			(hasClock && asString(sample["clock_id"]) != clock) {
			return evidence.NewEvidenceError("sample_trial_identity_mismatch")
		}
	}
	return nil
}

func validateSampleDocument(sample map[string]any) error {
	if sample == nil {
		return &ContractError{Field: "sample", Reason: "invalid sample"}
	}
	for _, k := range []string{"experiment_id", "trial_id", "run_id", "clock_id", "utc", "phase", "metric_name", "unit", "source"} {
		s, ok := sample[k].(string)
		if !ok || s == "" {
			return &ContractError{Field: "sample." + k, Reason: "required string"}
		}
	}
	if !validSamplePhases[asString(sample["phase"])] {
		return &ContractError{Field: "sample.phase", Reason: "invalid phase"}
	}
	if seq, ok := strictInt(sample["seq"]); !ok || seq < 1 {
		return &ContractError{Field: "sample.seq", Reason: "positive integer required"}
	}
	if reqID := sample["request_id"]; reqID != nil {
		if s, ok := reqID.(string); !ok || s == "" {
			return &ContractError{Field: "sample.request_id", Reason: "invalid request_id"}
		}
	}
	startNS, okS := strictInt(sample["read_started_ns"])
	endNS, okE := strictInt(sample["read_finished_ns"])
	if !okS || !okE || startNS < 0 || endNS < startNS {
		return &ContractError{Field: "sample.read_finished_ns", Reason: "invalid read timestamps"}
	}
	if (sample["value"] == nil) != (sample["missing_reason"] != nil) {
		return &ContractError{Field: "sample.missing_reason", Reason: "required exactly when value is missing"}
	}
	if mr := sample["missing_reason"]; mr != nil {
		if s, ok := mr.(string); !ok || s == "" {
			return &ContractError{Field: "sample.missing_reason", Reason: "non-empty label required"}
		}
	}
	for _, pk := range []string{"server_pid", "process_start_ticks"} {
		if v := sample[pk]; v != nil {
			if n, ok := strictInt(v); !ok || n < 1 {
				return &ContractError{Field: "sample." + pk, Reason: "positive integer required"}
			}
		}
	}
	coll, hasColl := sample["collector"]
	if !hasColl {
		return validateMemorySample(sample)
	}
	switch asString(coll) {
	case "linux-resource.v2", "macos-resource.v1":
		return validateResourceSample(sample)
	case "linux-sensors.v2", "macos-smc.v1":
		return validateSensorSample(sample)
	case "nvidia-gpu-memory.v1":
		return validateGPUMemorySample(sample)
	default:
		return &ContractError{Field: "sample.collector", Reason: "unsupported collector"}
	}
}

func validateMemorySample(sample map[string]any) error {
	if len(sample) != 18 {
		return &ContractError{Field: "sample", Reason: "unexpected memory sample fields"}
	}
	mn := asString(sample["metric_name"])
	if (mn != "system_mem_available" && mn != "service_rss") || asString(sample["unit"]) != "bytes" {
		return &ContractError{Field: "sample.metric_name", Reason: "invalid memory metric"}
	}
	if sample["value"] != nil && !IsNonNegInt(sample["value"]) {
		return &ContractError{Field: "sample.value", Reason: "non-negative integer required"}
	}
	if mn == "service_rss" && sample["value"] != nil && (sample["server_pid"] == nil || sample["process_start_ticks"] == nil) {
		return &ContractError{Field: "sample.server_pid", Reason: "RSS requires process identity"}
	}
	return nil
}

func validateResourceSample(sample map[string]any) error {
	mn := asString(sample["metric_name"])
	if mn != "service_cpu_ticks" && mn != "system_swap_in" && mn != "system_swap_out" {
		return &ContractError{Field: "sample.metric_name", Reason: "invalid resource metric"}
	}
	cpu := mn == "service_cpu_ticks"
	if sample["value"] != nil && !IsNonNegInt(sample["value"]) {
		return &ContractError{Field: "sample.value", Reason: "non-negative integer required"}
	}
	if asString(sample["collector"]) == "macos-resource.v1" {
		src := asString(sample["source"])
		validSrc := (cpu && src == "psutil:Process.cpu_times:user+system") ||
			(mn == "system_swap_in" && (src == "vm_stat:Swapins" || src == "host_statistics64:swapins")) ||
			(mn == "system_swap_out" && (src == "vm_stat:Swapouts" || src == "host_statistics64:swapouts"))
		if !validSrc {
			return &ContractError{Field: "sample.source", Reason: "macOS collector source mismatch"}
		}
		if cpu && sample["clock_ticks_per_second"] != nil {
			if hz, ok := strictInt(sample["clock_ticks_per_second"]); !ok || hz != 1_000_000 {
				return &ContractError{Field: "sample.clock_ticks_per_second", Reason: "macOS CPU uses microsecond ticks"}
			}
		}
	}
	if sample["value"] == nil && sample["raw_cpu"] != nil {
		return &ContractError{Field: "sample.raw_cpu", Reason: "missing counter cannot retain raw_cpu"}
	}
	wantUnit := "pages"
	if cpu {
		wantUnit = "ticks"
	}
	if asString(sample["unit"]) != wantUnit {
		return &ContractError{Field: "sample.unit", Reason: "counter unit mismatch"}
	}
	if sample["value"] != nil {
		if sample["boot_id"] == nil {
			return &ContractError{Field: "sample.boot_id", Reason: "boot identity required"}
		}
		if cpu {
			if sample["server_pid"] == nil || sample["process_start_ticks"] == nil {
				return &ContractError{Field: "sample.server_pid", Reason: "CPU requires process identity"}
			}
			rc, okRC := sample["raw_cpu"].(map[string]any)
			u, okU := strictInt(asMap(rc)["user_ticks"])
			s, okS := strictInt(asMap(rc)["system_ticks"])
			v, _ := strictInt(sample["value"])
			if sample["clock_ticks_per_second"] == nil || !okRC || !okU || !okS || u < 0 || s < 0 || v != u+s {
				return &ContractError{Field: "sample.value", Reason: "CPU counter components differ"}
			}
		} else if sample["page_size_bytes"] == nil {
			return &ContractError{Field: "sample.page_size_bytes", Reason: "swap page_size_bytes required"}
		}
	}
	if cpu && sample["page_size_bytes"] != nil {
		return &ContractError{Field: "sample.page_size_bytes", Reason: "CPU is not a page counter"}
	}
	if !cpu && (sample["server_pid"] != nil || sample["process_start_ticks"] != nil || sample["raw_cpu"] != nil || sample["clock_ticks_per_second"] != nil) {
		return &ContractError{Field: "sample.server_pid", Reason: "host swap is not process attribution"}
	}
	return nil
}

func validateSensorSample(sample map[string]any) error {
	mn := asString(sample["metric_name"])
	if mn != "temperature" && mn != "frequency" {
		return &ContractError{Field: "sample.metric_name", Reason: "invalid sensor metric"}
	}
	thermal := mn == "temperature"
	macos := asString(sample["collector"]) == "macos-smc.v1"
	sem := asString(sample["semantics"])
	if macos && (!thermal || sem != "smc_key_reported" || !sampleMacOSSourceRe.MatchString(asString(sample["source"]))) {
		return &ContractError{Field: "sample.source", Reason: "macOS temperature source mismatch"}
	}
	wantUnit := "Hz"
	if thermal {
		wantUnit = "celsius"
	}
	if asString(sample["unit"]) != wantUnit {
		return &ContractError{Field: "sample.unit", Reason: "sensor unit mismatch"}
	}
	if !macos && ((sem == "thermal_zone_reported") != thermal || sem == "smc_key_reported") {
		return &ContractError{Field: "sample.semantics", Reason: "sensor semantics mismatch"}
	}
	if sample["server_pid"] != nil || sample["process_start_ticks"] != nil {
		return &ContractError{Field: "sample.server_pid", Reason: "sensor is not process attribution"}
	}
	raw := sample["raw_value"]
	if (raw == nil) != (sample["value"] == nil) {
		return &ContractError{Field: "sample.raw_value", Reason: "raw and converted values must agree"}
	}
	if raw != nil {
		rawF, okR := strictFiniteFloat(raw)
		valF, okV := strictFiniteFloat(sample["value"])
		if !okR || !okV {
			return &ContractError{Field: "sample.raw_value", Reason: "finite number required"}
		}
		if !macos {
			if _, okI := strictInt(raw); !okI {
				return &ContractError{Field: "sample.raw_value", Reason: "Linux sensor raw value must be int"}
			}
		}
		if macos {
			if rawF < -273.15 || rawF > 200 {
				return &ContractError{Field: "sample.raw_value", Reason: "invalid sensor range"}
			}
		} else if thermal {
			if rawF < -273150 {
				return &ContractError{Field: "sample.raw_value", Reason: "invalid sensor range"}
			}
		} else if rawF <= 0 {
			return &ContractError{Field: "sample.raw_value", Reason: "invalid sensor range"}
		}
		scale := 1000.0
		if macos {
			scale = 1.0
		} else if thermal {
			scale = 0.001
		}
		if math.Abs(valF-rawF*scale) > 1e-12 {
			return &ContractError{Field: "sample.value", Reason: "sensor conversion mismatch"}
		}
	}
	return nil
}

func validateGPUMemorySample(sample map[string]any) error {
	if asString(sample["metric_name"]) != "service_gpu_memory" ||
		asString(sample["source"]) != "nvidia-smi:query-compute-apps:used_memory" ||
		asString(sample["unit"]) != "bytes" {
		return &ContractError{Field: "sample.metric_name", Reason: "invalid GPU memory sample"}
	}
	if sample["value"] != nil && !IsNonNegInt(sample["value"]) {
		return &ContractError{Field: "sample.value", Reason: "non-negative integer required"}
	}
	if sample["server_pid"] == nil || sample["process_start_ticks"] == nil {
		return &ContractError{Field: "sample.server_pid", Reason: "GPU memory requires process identity"}
	}
	return nil
}
