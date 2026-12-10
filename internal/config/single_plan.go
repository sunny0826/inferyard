package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const defaultScorerVersion = "phase2.v3"

// DefaultDefinitionVersions returns a fresh copy of DEFAULT_DEFINITION_VERSIONS
// matching config/planning.py.
func DefaultDefinitionVersions() map[string]any {
	return map[string]any{
		"measurement": "phase2.v1",
		"scoring":     defaultScorerVersion,
		"comparison":  "phase2.v1",
	}
}

// FixedSerialExecution returns a fresh copy of FIXED_SERIAL_EXECUTION
// matching config/planning.py.
func FixedSerialExecution() map[string]any {
	return map[string]any{
		"concurrency":        int64(1),
		"automatic_retries":  int64(0),
		"order":              "fixed",
		"seed":               nil,
		"service_transition": "operator_verified",
	}
}

// LocalSafety returns a copy of safety with max_external_cpu_percent set to nil,
// matching config/single_plan.py:local_safety.
func LocalSafety(safety map[string]any) map[string]any {
	out := deepCopyMap(safety)
	if out == nil {
		out = map[string]any{}
	}
	out["max_external_cpu_percent"] = nil
	return out
}

// RequireBundleReview validates bundle structure and semantics without requiring
// approval hash records, matching config/bundle.py:require_review.
func RequireBundleReview(bundle map[string]any) error {
	_, err := validateBundleForPlan(bundle)
	return err
}

// ComparisonOverhead computes the declared trial overhead budget in seconds,
// preserving Python int vs float semantics (config/comparison_plan.py:comparison_overhead).
func ComparisonOverhead(cfg map[string]any, count int) (any, error) {
	n, err := comparisonOverheadNum(cfg, int64(count))
	if err != nil {
		return nil, err
	}
	return n.toAny(), nil
}

func comparisonOverheadNum(cfg map[string]any, count int64) (pyNum, error) {
	ex, ok := asMap(cfg["execution"])
	if !ok {
		return pyNum{}, &evidence.ContractError{Field: "config.execution", Reason: "required field missing"}
	}
	tel, ok := asMap(cfg["telemetry"])
	if !ok {
		return pyNum{}, &evidence.ContractError{Field: "config.telemetry", Reason: "required field missing"}
	}
	warmup, ok := asInt64(ex["warmup_count"])
	if !ok || !isStrictInt(ex["warmup_count"]) {
		return pyNum{}, &evidence.ContractError{Field: "config.execution.warmup_count", Reason: "invalid type or non-finite number"}
	}
	timeout, ok := toPyNum(ex["timeout_seconds"])
	if !ok {
		return pyNum{}, &evidence.ContractError{Field: "config.execution.timeout_seconds", Reason: "invalid type or non-finite number"}
	}
	idleWait, ok := toPyNum(ex["idle_wait_seconds"])
	if !ok {
		return pyNum{}, &evidence.ContractError{Field: "config.execution.idle_wait_seconds", Reason: "invalid type or non-finite number"}
	}
	baseline, ok := toPyNum(tel["baseline_seconds"])
	if !ok {
		return pyNum{}, &evidence.ContractError{Field: "config.telemetry.baseline_seconds", Reason: "invalid type or non-finite number"}
	}
	auxiliary := 2 + warmup
	auxNum := pyNum{isFloat: false, i: auxiliary, f: float64(auxiliary)}
	idleSlots := count + auxiliary + 1
	idleNum := pyNum{isFloat: false, i: idleSlots, f: float64(idleSlots)}
	return addPyNum(addPyNum(mulPyNum(auxNum, timeout), mulPyNum(idleNum, idleWait)), baseline), nil
}

func validateBundleForPlan(bundle map[string]any) ([]byte, error) {
	if bundle == nil {
		return nil, &evidence.ContractError{
			Field:  "bundle.schema_version",
			Reason: "unsupported schema version; explicit migration required",
		}
	}
	sv, hasSV := bundle["schema_version"]
	if !hasSV || !isStrictInt(sv) {
		return nil, &evidence.ContractError{
			Field:  "bundle.schema_version",
			Reason: "unsupported schema version; explicit migration required",
		}
	}
	if iv, ok := asInt64(sv); !ok || iv != SchemaVersion {
		return nil, &evidence.ContractError{
			Field:  "bundle.schema_version",
			Reason: "unsupported schema version; explicit migration required",
		}
	}
	raw, err := canonicaljson.MarshalCompact(bundle)
	if err != nil {
		return nil, &evidence.ContractError{Field: "bundle", Reason: "invalid type or non-finite number"}
	}
	if _, err := bundles.ValidateBundleBytes(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func newUUIDv4Hex() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:]), nil
}

func normalizeIntValue(v any) any {
	if isStrictInt(v) {
		if iv, ok := asInt64(v); ok {
			return iv
		}
	}
	return deepCopyValue(v)
}

// CompileSinglePlan freezes an in-memory single-service workload into the same
// trial plan contract as multi-workload experiments, matching config/single_plan.py.
// When experimentID is empty, a fresh "single-<uuid4hex>" identifier is generated.
func CompileSinglePlan(cfg map[string]any, bundle map[string]any, experimentID string) (map[string]any, error) {
	if err := validateConfigDocument("config", cfg); err != nil {
		return nil, err
	}
	cfgBytes, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		return nil, &evidence.ContractError{Field: "config", Reason: "invalid type or non-finite number"}
	}
	cfgSHA := evidence.SHA256Bytes(cfgBytes)

	bundleBytes, err := validateBundleForPlan(bundle)
	if err != nil {
		return nil, err
	}
	bundleSHA := evidence.SHA256Bytes(bundleBytes)

	rawCases, _ := asSlice(bundle["cases"])
	caseIDs := make([]any, len(rawCases))
	for i, rc := range rawCases {
		cm, _ := asMap(rc)
		caseIDs[i] = stringVal(cm["case_id"])
	}
	count := int64(len(rawCases))

	ex, _ := asMap(cfg["execution"])
	timeout, ok := toPyNum(ex["timeout_seconds"])
	if !ok {
		return nil, &evidence.ContractError{Field: "config.execution.timeout_seconds", Reason: "invalid type or non-finite number"}
	}
	overhead, err := comparisonOverheadNum(cfg, count)
	if err != nil {
		return nil, err
	}

	purpose := "quality"
	if stringVal(bundle["task_protocol"]) == "performance" {
		purpose = "performance"
	}
	gen, _ := asMap(cfg["generation"])
	workload := map[string]any{
		"workload_id":             "single",
		"purpose":                 purpose,
		"config":                  map[string]any{"path": "config.frozen.json", "sha256": cfgSHA},
		"bundle":                  map[string]any{"path": "bundle.json", "sha256": bundleSHA},
		"protocol":                map[string]any{"kind": "fixed", "case_ids": caseIDs},
		"repeats":                 int64(1),
		"timeout_seconds":         timeout.toAny(),
		"overhead_budget_seconds": overhead.toAny(),
		"input_target_tokens":     nil,
		"output_budget_tokens":    normalizeIntValue(gen["max_tokens"]),
	}

	expID := experimentID
	if expID == "" {
		u, err := newUUIDv4Hex()
		if err != nil {
			return nil, err
		}
		expID = "single-" + u
	}

	countNum := pyNum{isFloat: false, i: count, f: float64(count)}
	maxWall := addPyNum(mulPyNum(countNum, timeout), overhead)
	outCfg, _ := asMap(cfg["output"])
	experiment := map[string]any{
		"schema_version":      int64(SchemaVersion),
		"experiment_id":       expID,
		"name":                "Single service measurement",
		"definition_versions": DefaultDefinitionVersions(),
		"execution":           FixedSerialExecution(),
		"comparison":          map[string]any{"mode": "side-by-side", "factor": nil},
		"budget": map[string]any{
			"max_requests":               count,
			"max_wall_seconds":           maxWall.toAny(),
			"min_disk_bytes":             normalizeIntValue(outCfg["min_disk_bytes"]),
			"min_available_memory_bytes": normalizeIntValue(outCfg["min_available_memory_bytes"]),
		},
		"workloads": []any{workload},
	}
	if IsLocalConfig(cfg) {
		safety, _ := asMap(cfg["safety"])
		experiment["safety"] = LocalSafety(safety)
	}
	if cond, ok := asMap(cfg["conditions"]); ok {
		if envAdm, exists := cond["environment_admission"]; exists {
			experiment["environment_admission"] = deepCopyValue(envAdm)
		}
	}
	return CompilePlan(experiment)
}

// PlanFromExperiment previews (when outDir == "") or freezes an experiment file
// into outDir, matching application/dispatch.py for `inferyard plan --experiment`.
func PlanFromExperiment(experimentPath, outDir string) (map[string]any, error) {
	if outDir == "" {
		plan, _, err := PreparePlan(experimentPath, "")
		if err != nil {
			return nil, err
		}
		return plan, nil
	}
	return WritePlan(experimentPath, outDir, "")
}
