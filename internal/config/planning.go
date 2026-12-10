package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var defaultPlanLimitations = []any{
	"live_identity_and_capability_checks_required",
	"template_token_budget_requires_live_preflight",
	"operator_service_preparation_time_excluded",
	"overhead_is_a_declared_budget_not_a_measured_prediction",
}

// PlanHash computes the canonical SHA-256 hex digest of plan with plan_sha256 stripped
// and NO trailing newline, matching contracts/plan_math.py:plan_hash.
func PlanHash(plan map[string]any) (string, error) {
	if plan == nil {
		return "", &evidence.ContractError{Field: "plan", Reason: "invalid type or non-finite number"}
	}
	payload := make(map[string]any, len(plan))
	for k, v := range plan {
		if k == "plan_sha256" {
			continue
		}
		payload[k] = v
	}
	return canonicaljson.Digest(payload, false)
}

func workloadBudgetNums(workload map[string]any) (int64, pyNum, pyNum, error) {
	proto, ok := asMap(workload["protocol"])
	if !ok {
		return 0, pyNum{}, pyNum{}, &evidence.ContractError{Field: "workload.protocol", Reason: "invalid type or non-finite number"}
	}
	var limit int64
	if proto["kind"] == "fixed" {
		cases, _ := asSlice(proto["case_ids"])
		limit = int64(len(cases))
	} else {
		limit, _ = asInt64(proto["max_requests"])
	}
	timeout, ok := toPyNum(workload["timeout_seconds"])
	if !ok {
		return 0, pyNum{}, pyNum{}, &evidence.ContractError{Field: "workload.timeout_seconds", Reason: "invalid type or non-finite number"}
	}
	overhead, ok := toPyNum(workload["overhead_budget_seconds"])
	if !ok {
		return 0, pyNum{}, pyNum{}, &evidence.ContractError{Field: "workload.overhead_budget_seconds", Reason: "invalid type or non-finite number"}
	}
	limitNum := pyNum{isFloat: false, i: limit, f: float64(limit)}
	reqSec := mulPyNum(limitNum, timeout)
	activeSec := reqSec
	if proto["kind"] != "fixed" {
		dur, ok1 := toPyNum(proto["duration_seconds"])
		drain, ok2 := toPyNum(proto["drain_timeout_seconds"])
		if !ok1 || !ok2 {
			return 0, pyNum{}, pyNum{}, &evidence.ContractError{Field: "workload.protocol", Reason: "invalid type or non-finite number"}
		}
		activeSec = addPyNum(dur, drain)
	}
	totalSec := addPyNum(activeSec, overhead)
	return limit, reqSec, totalSec, nil
}

// WorkloadBudget mirrors contracts/plan_math.py:workload_budget, preserving int64 vs float64.
func WorkloadBudget(workload map[string]any) (limit int64, requestSeconds any, totalSeconds any, err error) {
	lim, req, tot, err := workloadBudgetNums(workload)
	if err != nil {
		return 0, nil, nil, err
	}
	return lim, req.toAny(), tot.toAny(), nil
}

// CompilePlan mirrors config/planning.py:compile_plan.
func CompilePlan(experiment map[string]any) (map[string]any, error) {
	if err := requireInput(experiment, "experiment"); err != nil {
		return nil, err
	}
	if err := validateExperimentDocument(experiment); err != nil {
		return nil, err
	}
	workloads, _ := asSlice(experiment["workloads"])
	if experiment["capacity_stop"] != nil {
		for _, rw := range workloads {
			w, _ := asMap(rw)
			proto, _ := asMap(w["protocol"])
			if proto["kind"] != "fixed" || w["purpose"] != "performance" || w["input_target_tokens"] == nil {
				return nil, &evidence.ContractError{
					Field:  "experiment.capacity_stop",
					Reason: "requires fixed performance length workloads",
				}
			}
		}
	}

	budget, _ := asMap(experiment["budget"])
	maxReqs, _ := asInt64(budget["max_requests"])
	ex, _ := asMap(experiment["execution"])
	orderMode := stringVal(ex["order"])
	expID := stringVal(experiment["experiment_id"])
	var seedInt int64
	if orderMode == "seeded" {
		seedInt, _ = asInt64(ex["seed"])
	}

	trials := make([]any, 0)
	var entries int64
	var sumReqLimit int64
	sumReqSec := pyNum{isFloat: false, i: 0, f: 0}
	sumTotSec := pyNum{isFloat: false, i: 0, f: 0}

	for _, rw := range workloads {
		w, _ := asMap(rw)
		wid := stringVal(w["workload_id"])
		repeats, _ := asInt64(w["repeats"])
		proto, _ := asMap(w["protocol"])
		cases, _ := stringSlice(proto["case_ids"])

		var explicitOrders [][]string
		if rawExp, exists := w["repeat_case_orders"]; exists && rawExp != nil {
			sl, _ := asSlice(rawExp)
			if int64(len(sl)) != repeats {
				return nil, &evidence.ContractError{
					Field:  "experiment.workloads.repeat_case_orders",
					Reason: "one exact permutation per repeat required",
				}
			}
			sortedCases := append([]string(nil), cases...)
			sort.Strings(sortedCases)
			explicitOrders = make([][]string, len(sl))
			for idx, ro := range sl {
				ord, ok := stringSlice(ro)
				if !ok || len(ord) != len(cases) {
					return nil, &evidence.ContractError{
						Field:  "experiment.workloads.repeat_case_orders",
						Reason: "one exact permutation per repeat required",
					}
				}
				sortedOrd := append([]string(nil), ord...)
				sort.Strings(sortedOrd)
				if !sameStringSlice(sortedOrd, sortedCases) {
					return nil, &evidence.ContractError{
						Field:  "experiment.workloads.repeat_case_orders",
						Reason: "one exact permutation per repeat required",
					}
				}
				explicitOrders[idx] = ord
			}
		}

		entries += int64(len(cases)) * repeats
		if entries > 100_000 {
			return nil, &evidence.ContractError{Field: "experiment.workloads", Reason: "plan case expansion limit exceeded"}
		}
		limit, reqSec, totSec, err := workloadBudgetNums(w)
		if err != nil {
			return nil, err
		}
		if sumReqLimit+limit*repeats > maxReqs {
			return nil, &evidence.ContractError{Field: "experiment.budget.max_requests", Reason: "request budget exceeded"}
		}
		if int64(len(trials))+repeats > 10_000 {
			return nil, &evidence.ContractError{Field: "experiment.workloads.repeats", Reason: "plan expansion limit exceeded"}
		}
		for rep := int64(0); rep < repeats; rep++ {
			key := fmt.Sprintf("%s:%s:%d", expID, wid, rep)
			var order []string
			if explicitOrders != nil {
				order = append([]string(nil), explicitOrders[rep]...)
			} else {
				order = append([]string(nil), cases...)
				if orderMode == "seeded" {
					seedSum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", seedInt, key)))
					pySeededShuffle(seedSum[:], order)
				}
			}
			idSum := sha256.Sum256([]byte(key))
			trialID := "trial-" + hex.EncodeToString(idSum[:])[:32]
			trials = append(trials, map[string]any{
				"trial_id":                 trialID,
				"workload_id":              wid,
				"repeat_index":             rep,
				"case_order":               stringSliceToAny(order),
				"request_limit":            limit,
				"request_budget_seconds":   reqSec.toAny(),
				"total_budget_seconds":     totSec.toAny(),
				"requires_service_handoff": true,
			})
			sumReqLimit += limit
			sumReqSec = addPyNum(sumReqSec, reqSec)
			sumTotSec = addPyNum(sumTotSec, totSec)
		}
	}

	plan := map[string]any{
		"schema_version":         int64(SchemaVersion),
		"plan_sha256":            strings.Repeat("0", 64),
		"experiment":             deepCopyMap(experiment),
		"runtime_bindings":       []any{},
		"trials":                 trials,
		"request_limit":          sumReqLimit,
		"request_budget_seconds": sumReqSec.toAny(),
		"total_budget_seconds":   sumTotSec.toAny(),
		"limitations":            deepCopyValue(defaultPlanLimitations),
	}
	digest, err := PlanHash(plan)
	if err != nil {
		return nil, err
	}
	plan["plan_sha256"] = digest
	if err := evidence.RequireCore(plan, "plan"); err != nil {
		return nil, err
	}
	if err := evidence.RequireCore(plan["experiment"], "experiment"); err != nil {
		return nil, err
	}
	if err := validatePlanDocument(plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// PreparePlan mirrors config/planning.py:prepare_plan.
func PreparePlan(sourcePath string, sourceDirectory string) (map[string]any, map[string][]byte, error) {
	raw, err := ReadDocument(sourcePath)
	if err != nil {
		return nil, nil, err
	}
	var incoming map[string]any
	if strings.EqualFold(filepath.Ext(sourcePath), ".toml") {
		incoming, err = ParseTOML(raw, "experiment", "invalid input encoding or TOML")
	} else {
		incoming, err = ParseJSONObject(raw, "experiment")
	}
	if err != nil {
		return nil, nil, err
	}
	plan, err := CompilePlan(incoming)
	if err != nil {
		return nil, nil, err
	}
	sourceParent := filepath.Dir(sourcePath)
	artifacts := map[string][]byte{}
	positionFamilies := map[string][]byte{}
	bindings := []any{}
	expProfile := stringVal(incoming["profile"])

	workloads, _ := asSlice(incoming["workloads"])
	for _, rw := range workloads {
		w, _ := asMap(rw)
		loaded := map[string]map[string]any{}
		for _, kind := range []string{"config", "bundle"} {
			ref, _ := asMap(w[kind])
			refPath := stringVal(ref["path"])
			if refPath == "plan.json" || refPath == "experiment.json" || strings.HasPrefix(refPath, "runtime-configs/") || refPath == "runtime-configs" {
				return nil, nil, &evidence.ContractError{Field: "experiment.workloads", Reason: "reserved artifact name"}
			}
			fullPath, content, err := SourceBytes(sourceParent, ref)
			if err != nil {
				return nil, nil, err
			}
			if kind == "config" && strings.EqualFold(filepath.Ext(fullPath), ".toml") {
				cfgDoc, err := LoadConfig(fullPath)
				if err != nil {
					return nil, nil, err
				}
				loaded[kind] = cfgDoc
			} else if kind == "bundle" {
				if err := requireInputForJSON(content, "bundle"); err != nil {
					return nil, nil, err
				}
				bdoc, err := bundles.ValidateBundleBytes(content)
				if err != nil {
					return nil, nil, err
				}
				loaded[kind] = bdoc
			} else {
				obj, err := ParseJSONObject(content, "experiment.workloads")
				if err != nil {
					return nil, nil, err
				}
				if err := requireInput(obj, kind); err != nil {
					return nil, nil, err
				}
				if err := validateConfigDocument(kind, obj); err != nil {
					return nil, nil, err
				}
				loaded[kind] = obj
			}
			if prev, exists := artifacts[refPath]; exists && string(prev) != string(content) {
				return nil, nil, evidence.NewEvidenceError("plan_reference_collision")
			}
			artifacts[refPath] = content
		}
		cfgDoc, bdoc := loaded["config"], loaded["bundle"]
		if err := ValidateRuntimeConfig(cfgDoc); err != nil {
			return nil, nil, err
		}
		if err := ValidateWorkloadInputs(w, cfgDoc, bdoc, expProfile); err != nil {
			return nil, nil, err
		}
		if err := registerPositionFamilies(w, bdoc, positionFamilies); err != nil {
			return nil, nil, err
		}
		cfgRef, _ := asMap(w["config"])
		bndRef, _ := asMap(w["bundle"])
		cfgFullPath := filepath.Join(sourceParent, filepath.FromSlash(stringVal(cfgRef["path"])))
		cfgBundle, _ := asMap(cfgDoc["bundle"])
		corpusPath, err := resolveFrom(filepath.Dir(cfgFullPath), stringVal(cfgBundle["path"]))
		if err != nil {
			return nil, nil, err
		}
		corpusRaw, err := ReadDocument(corpusPath)
		if err != nil {
			return nil, nil, err
		}
		if evidence.SHA256Bytes(corpusRaw) != stringVal(bndRef["sha256"]) {
			return nil, nil, &evidence.ContractError{Field: "experiment.workloads.bundle", Reason: "config and bundle content differ"}
		}
		origin := filepath.Dir(cfgFullPath)
		if sourceDirectory != "" {
			origin = sourceDirectory
		}
		resolvedOrigin, err := resolvePath(origin)
		if err != nil {
			return nil, nil, err
		}
		binding, snapshot, err := RuntimeSnapshot(w, artifacts[stringVal(cfgRef["path"])], resolvedOrigin)
		if err != nil {
			return nil, nil, err
		}
		bindings = append(bindings, binding)
		bindCfg, _ := asMap(binding["config"])
		artifacts[stringVal(bindCfg["path"])] = snapshot
	}

	plan["runtime_bindings"] = bindings
	digest, err := PlanHash(plan)
	if err != nil {
		return nil, nil, err
	}
	plan["plan_sha256"] = digest
	if err := evidence.RequireCore(plan, "plan"); err != nil {
		return nil, nil, err
	}
	if err := evidence.RequireCore(plan["experiment"], "experiment"); err != nil {
		return nil, nil, err
	}
	if err := validatePlanDocument(plan); err != nil {
		return nil, nil, err
	}
	return plan, artifacts, nil
}

// WritePlan mirrors config/planning.py:write_plan.
func WritePlan(sourcePath, destination, sourceDirectory string) (map[string]any, error) {
	plan, artifacts, err := PreparePlan(sourcePath, sourceDirectory)
	if err != nil {
		return nil, err
	}
	resDest, err := resolvePath(destination)
	if err != nil {
		return nil, err
	}
	resSrcParent, err := resolvePath(filepath.Dir(sourcePath))
	if err != nil {
		return nil, err
	}
	if resDest == resSrcParent {
		return nil, evidence.NewEvidenceError("plan_output_overlaps_inputs")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(destination, 0o755); err != nil {
		return nil, err
	}
	for rel, content := range artifacts {
		dst := filepath.Join(destination, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := evidence.AtomicBytesWithOverwrite(dst, content, false); err != nil {
			return nil, err
		}
	}
	expBytes, err := canonicaljson.MarshalCompact(plan["experiment"])
	if err != nil {
		return nil, err
	}
	planBytes, err := canonicaljson.MarshalCompact(plan)
	if err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytesWithOverwrite(filepath.Join(destination, "experiment.json"), expBytes, false); err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytesWithOverwrite(filepath.Join(destination, "plan.json"), planBytes, false); err != nil {
		return nil, err
	}
	return plan, nil
}

func requireInputForJSON(raw []byte, artifact string) error {
	obj, err := ParseJSONObject(raw, artifact)
	if err != nil {
		return err
	}
	return requireInput(obj, artifact)
}
