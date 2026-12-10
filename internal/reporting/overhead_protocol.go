package reporting

import (
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

const (
	overheadFirstEventDef = "first_event_abba.v1"
	overheadEngineRateDef = "engine_rate_abba.v1"
	overheadBlockGapDef   = "block_gap_abba.v1"
)

// OverheadOrder is the fixed ABBA arm order for collector overhead preflights.
var OverheadOrder = []string{"off", "on", "on", "off"}

var (
	overheadProtocolKeys = []string{
		"case_ids", "interval_ms", "tolerance_ratio", "max_wall_seconds",
		"config_sha256", "bundle_sha256", "tool_source_sha256",
	}
	overheadBlockStats = []string{"min", "p50", "p95", "max"}
)

// FreezeOverheadProtocolOptions holds inputs for FreezeOverheadProtocol.
type FreezeOverheadProtocolOptions struct {
	CaseIDs                  []string
	IntervalMS               int64
	ToleranceRatio           any
	MaxWallSeconds           any
	ConfigSHA256             string
	BundleSHA256             string
	ToolSourceSHA256         string
	CommonObserver           bool
	BoundaryObserver         bool
	FirstEventToleranceRatio any
	EngineRateToleranceRatio any
	BlockGapToleranceMS      any
	ResourceCollector        string
}

// ObserverContract returns the frozen common environment observer contract for v2 overhead protocols.
func ObserverContract(intervalMS int64, collector string) (map[string]any, error) {
	if collector == "" {
		collector = "linux-resource.v2"
	}
	if collector != "linux-resource.v2" && collector != "macos-resource.v1" {
		return nil, evidence.NewEvidenceError("unsupported_overhead_collector")
	}
	macos := collector == "macos-resource.v1"
	kind := "linux-environment-observer.v1"
	if macos {
		kind = "macos-environment-observer.v1"
	}
	out := map[string]any{
		"kind":                     kind,
		"environment_interval_ms":  int64(1000),
		"external_cpu_interval_ms": intervalMS,
		"external_cpu_boundary":    "request_end",
		"scope":                    "environment_identity_and_host_minus_bound_pid_cpu",
		"cost_scope":               "present_in_both_arms_not_measured_by_incremental_abba",
	}
	if macos {
		out["collector"] = collector
	}
	return out, nil
}

// BoundaryContract returns the frozen outside-request boundary observer contract for v3 overhead protocols.
func BoundaryContract(collector string) (map[string]any, error) {
	if collector == "" {
		collector = "linux-resource.v2"
	}
	if collector != "linux-resource.v2" && collector != "macos-resource.v1" {
		return nil, evidence.NewEvidenceError("unsupported_overhead_collector")
	}
	macos := collector == "macos-resource.v1"
	kind := "outside-request-environment.v1"
	if macos {
		kind = "outside-request-environment.macos.v1"
	}
	out := map[string]any{
		"kind":       kind,
		"boundaries": []string{"before_send", "after_terminal"},
		"sources":    []string{"environment_snapshot", "host_minus_bound_pid_cpu"},
		"scope":      "outside_request_timing_shared_guard_not_continuous_monitoring",
	}
	if macos {
		out["collector"] = collector
	}
	return out, nil
}

func firstEventContract(tolerance any) (map[string]any, error) {
	f, ok := strictFiniteFloat(tolerance)
	if !ok || f < 0 || f >= 1 {
		return nil, evidence.NewEvidenceError("invalid_first_event_overhead_tolerance")
	}
	return map[string]any{
		"definition":      overheadFirstEventDef,
		"metric_ids":      []string{"L01", "L02"},
		"tolerance_ratio": tolerance,
		"statistic":       "max_absolute_adjacent_pair_case_median_relative_latency_change",
		"missing_policy":  "every_case_in_every_arm_requires_positive_first_event_latency",
	}, nil
}

func engineRateContract(tolerance any) (map[string]any, error) {
	f, ok := strictFiniteFloat(tolerance)
	if !ok || f < 0 || f >= 1 {
		return nil, evidence.NewEvidenceError("invalid_engine_rate_overhead_tolerance")
	}
	return map[string]any{
		"definition":        overheadEngineRateDef,
		"metric_ids":        []string{"L06", "L07"},
		"timing_definition": timing.Definition,
		"tolerance_ratio":   tolerance,
		"statistic":         "max_absolute_adjacent_pair_case_median_relative_rate_change",
		"work_policy":       "equal_processed_and_cache_tokens_per_case_across_four_arms",
		"missing_policy":    "every_case_in_every_arm_requires_positive_verified_engine_rate",
	}, nil
}

func blockGapContract(toleranceMS any) (map[string]any, error) {
	f, ok := strictFiniteFloat(toleranceMS)
	if !ok || f < 0 {
		return nil, evidence.NewEvidenceError("invalid_block_gap_overhead_tolerance")
	}
	stats := make([]string, len(overheadBlockStats))
	for i, s := range overheadBlockStats {
		stats[i] = "within_request_" + s
	}
	return map[string]any{
		"definition":      overheadBlockGapDef,
		"metric_id":       "L05",
		"statistics":      stats,
		"tolerance_ms":    toleranceMS,
		"statistic":       "max_absolute_adjacent_pair_case_median_gap_change_ms",
		"shape_policy":    "equal_decoded_delta_channel_sequence_per_case",
		"missing_policy":  "every_case_every_arm_finite_nonnegative_statistic_p95_requires_20_gaps",
		"quantile_method": "nearest_rank.phase2.v1",
		"scope":           "client_decoded_chunks_not_token_itl_or_exact_text_boundary_identity",
	}, nil
}

// FreezeOverheadProtocol builds and hashes a canonical collector_overhead_abba.v1/.v2/.v3 protocol.
func FreezeOverheadProtocol(opts FreezeOverheadProtocolOptions) (map[string]any, error) {
	collector := opts.ResourceCollector
	if collector == "" {
		collector = "linux-resource.v2"
	}
	return freezeOverheadProtocolRaw(
		opts.CaseIDs, opts.IntervalMS, opts.ToleranceRatio, opts.MaxWallSeconds,
		opts.ConfigSHA256, opts.BundleSHA256, opts.ToolSourceSHA256,
		opts.CommonObserver, opts.BoundaryObserver,
		opts.FirstEventToleranceRatio, opts.EngineRateToleranceRatio, opts.BlockGapToleranceMS,
		collector,
	)
}

func freezeOverheadProtocolRaw(
	rawCaseIDs, rawIntervalMS, toleranceRatio, maxWallSeconds any,
	configSHA, bundleSHA, toolSourceSHA any,
	commonObserver, boundaryObserver bool,
	firstEventTol, engineRateTol, blockGapTol any,
	rawCollector any,
) (map[string]any, error) {
	collector, okColl := rawCollector.(string)
	if !okColl || (collector != "linux-resource.v2" && collector != "macos-resource.v1") {
		return nil, evidence.NewEvidenceError("unsupported_overhead_collector")
	}
	caseSlice, okCases := anySlice(rawCaseIDs)
	if !okCases {
		return nil, evidence.NewEvidenceError("invalid_overhead_protocol")
	}
	if len(caseSlice) == 0 {
		return nil, evidence.NewEvidenceError("overhead_requires_unique_frozen_cases")
	}
	caseIDs := make([]string, len(caseSlice))
	seenCases := make(map[string]bool, len(caseSlice))
	for i, item := range caseSlice {
		s, ok := item.(string)
		if !ok || s == "" || seenCases[s] {
			return nil, evidence.NewEvidenceError("overhead_requires_unique_frozen_cases")
		}
		seenCases[s] = true
		caseIDs[i] = s
	}
	intervalMS, okInt := strictPosInt(rawIntervalMS)
	if !okInt {
		return nil, evidence.NewEvidenceError("invalid_overhead_interval")
	}
	tolF, okTol := strictFiniteFloat(toleranceRatio)
	if !okTol || tolF < 0 || tolF >= 1 {
		return nil, evidence.NewEvidenceError("invalid_overhead_tolerance")
	}
	wallF, okWall := strictFiniteFloat(maxWallSeconds)
	if !okWall || wallF <= 0 {
		return nil, evidence.NewEvidenceError("invalid_overhead_wall_budget")
	}
	if !isExtHex64(configSHA) || !isExtHex64(bundleSHA) || !isExtHex64(toolSourceSHA) {
		return nil, evidence.NewEvidenceError("invalid_overhead_identity")
	}
	if commonObserver && boundaryObserver {
		return nil, evidence.NewEvidenceError("invalid_overhead_observer_mode")
	}

	protocol := map[string]any{
		"schema_version":     evidence.SchemaVersion,
		"kind":               "collector_overhead_abba.v1",
		"order":              append([]string(nil), OverheadOrder...),
		"case_ids":           caseIDs,
		"interval_ms":        intervalMS,
		"tolerance_ratio":    toleranceRatio,
		"max_wall_seconds":   maxWallSeconds,
		"config_sha256":      configSHA,
		"bundle_sha256":      bundleSHA,
		"tool_source_sha256": toolSourceSHA,
		"statistic":          "max_absolute_adjacent_pair_case_median_relative_latency_change",
		"output_policy":      "identical_content_reasoning_and_token_counts_per_case",
		"scope":              "declared_workload_and_interval_only",
	}
	if collector != "linux-resource.v2" {
		protocol["resource_collector"] = collector
	}
	if commonObserver {
		obs, err := ObserverContract(intervalMS, collector)
		if err != nil {
			return nil, err
		}
		protocol["kind"] = "collector_overhead_abba.v2"
		protocol["observer"] = obs
		protocol["scope"] = "incremental_resource_collection_with_common_environment_observer"
	}
	if boundaryObserver {
		bo, err := BoundaryContract(collector)
		if err != nil {
			return nil, err
		}
		protocol["kind"] = "collector_overhead_abba.v3"
		protocol["boundary_observer"] = bo
		protocol["scope"] = "full_in_request_collection_with_shared_outside_request_guards"
	}

	type extraSpec struct {
		key       string
		errReason string
		val       any
		build     func(any) (map[string]any, error)
	}
	for _, ex := range []extraSpec{
		{"first_event_contract", "first_event_overhead_requires_boundary_observer", firstEventTol, firstEventContract},
		{"engine_rate_contract", "engine_rate_overhead_requires_boundary_observer", engineRateTol, engineRateContract},
		{"block_gap_contract", "block_gap_overhead_requires_boundary_observer", blockGapTol, blockGapContract},
	} {
		if ex.val != nil {
			if !boundaryObserver {
				return nil, evidence.NewEvidenceError(ex.errReason)
			}
			contractDoc, err := ex.build(ex.val)
			if err != nil {
				return nil, err
			}
			protocol[ex.key] = contractDoc
		}
	}
	dig, err := canonicalDigest(protocol)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_overhead_protocol")
	}
	protocol["protocol_sha256"] = dig
	return protocol, nil
}

func extractOptionalContractField(protocol map[string]any, contractKey, field string) (any, error) {
	raw, exists := protocol[contractKey]
	if !exists || raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, evidence.NewEvidenceError("invalid_overhead_protocol")
	}
	return m[field], nil
}

// ValidateOverheadProtocol validates protocol by reconstructing it via FreezeOverheadProtocol
// and comparing every field including protocol_sha256.
func ValidateOverheadProtocol(protocol map[string]any) error {
	if protocol == nil {
		return evidence.NewEvidenceError("invalid_overhead_protocol")
	}
	for _, k := range overheadProtocolKeys {
		if _, exists := protocol[k]; !exists {
			return evidence.NewEvidenceError("invalid_overhead_protocol")
		}
	}
	var rawCollector any = "linux-resource.v2"
	if rc, exists := protocol["resource_collector"]; exists {
		rawCollector = rc
	}
	blockTol, err := extractOptionalContractField(protocol, "block_gap_contract", "tolerance_ms")
	if err != nil {
		return err
	}
	engineTol, err := extractOptionalContractField(protocol, "engine_rate_contract", "tolerance_ratio")
	if err != nil {
		return err
	}
	firstTol, err := extractOptionalContractField(protocol, "first_event_contract", "tolerance_ratio")
	if err != nil {
		return err
	}
	expected, err := freezeOverheadProtocolRaw(
		protocol["case_ids"], protocol["interval_ms"], protocol["tolerance_ratio"], protocol["max_wall_seconds"],
		protocol["config_sha256"], protocol["bundle_sha256"], protocol["tool_source_sha256"],
		protocol["kind"] == "collector_overhead_abba.v2",
		protocol["kind"] == "collector_overhead_abba.v3",
		firstTol, engineTol, blockTol, rawCollector,
	)
	if err != nil {
		return err
	}
	if !evidence.ValuesEqual(protocol, expected) {
		return evidence.NewEvidenceError("overhead_protocol_mismatch")
	}
	return nil
}
