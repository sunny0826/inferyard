package reporting

import (
	"context"
	"os"
	"path/filepath"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

var publicPlanLimitationsList = []string{
	"runtime_preflight_required",
	"artifact_bytes_not_verified",
	"not_independent_operator_acceptance",
}

func publicPlanLimitations() []string {
	return append([]string(nil), publicPlanLimitationsList...)
}

func fixedSerialExecution() map[string]any {
	return map[string]any{
		"concurrency":        int64(1),
		"automatic_retries":  int64(0),
		"order":              "fixed",
		"seed":               nil,
		"service_transition": "operator_verified",
	}
}

// WritePublicPlan verifies publicDir, checks the local configuration against the published
// declaration, validates the active scorer version, and materializes the private input snapshot,
// frozen plan, and reproduction.json into outDir.
func WritePublicPlan(ctx context.Context, publicDir, configPath, outDir string) (map[string]any, []string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
	}
	if _, err := VerifyPublicPackage(ctx, publicDir, ""); err != nil {
		return nil, nil, err
	}
	loaded, err := config.LoadConfigWithBundle(configPath)
	if err != nil {
		return nil, nil, err
	}
	_, matched, _, err := checkPublicConfigWithBundle(publicDir, loaded.Config, loaded.Bundle)
	if err != nil {
		return nil, nil, err
	}
	if !matched {
		return nil, nil, evidence.NewEvidenceError("public_local_configuration_mismatch")
	}
	candPath, err := evidence.LocalFile(publicDir, "candidate.json")
	if err != nil {
		return nil, nil, err
	}
	candidate, err := evidence.ReadJSONObject(candPath)
	if err != nil {
		return nil, nil, err
	}
	scorerVer := asString(asMap(asMap(candidate["reproduction"])["definitions"])["scoring"])
	if scorerVer != scoring.ScorerVersion {
		return nil, nil, evidence.NewEvidenceError("public_plan_scorer_source_mismatch")
	}
	lineage, err := buildPublicReproduction(publicDir, loaded, candidate, outDir)
	if err != nil {
		return nil, nil, err
	}
	return lineage, publicPlanLimitations(), nil
}

func buildPublicReproduction(
	publicDir string,
	loaded *config.LoadedConfig,
	candidate map[string]any,
	outDir string,
) (map[string]any, error) {
	reproduction := asMap(candidate["reproduction"])
	recipe := asMap(reproduction["workload"])
	bundle := deepCopyMap(loaded.Bundle)
	cfg := deepCopyMap(loaded.Config)
	bundleCases := asMapSlice(bundle["cases"])

	resolveCaseID := func(ref map[string]any) (string, error) {
		idx, ok := strictInt(ref["bundle_index"])
		if !ok || idx < 0 || idx >= int64(len(bundleCases)) {
			return "", evidence.NewEvidenceError("public_case_index_invalid")
		}
		c := bundleCases[idx]
		sha, err := canonicalDigest(c)
		if err != nil {
			return "", err
		}
		if sha != asString(ref["case_sha256"]) {
			return "", evidence.NewEvidenceError("public_case_hash_mismatch")
		}
		return asString(c["case_id"]), nil
	}

	rawOrders, okOrders := recipe["repeat_case_orders"].([]any)
	if !okOrders || len(rawOrders) == 0 {
		return nil, evidence.NewEvidenceError("public_repeat_orders_missing")
	}
	orders := make([]any, len(rawOrders))
	for i, rawOrd := range rawOrders {
		ordSlice, okOrd := rawOrd.([]any)
		if !okOrd {
			return nil, evidence.NewEvidenceError("public_case_index_invalid")
		}
		ids := make([]any, len(ordSlice))
		for j, rawRef := range ordSlice {
			ref := asMap(rawRef)
			if ref == nil {
				return nil, evidence.NewEvidenceError("public_case_index_invalid")
			}
			cid, err := resolveCaseID(ref)
			if err != nil {
				return nil, err
			}
			ids[j] = cid
		}
		orders[i] = ids
	}

	protocol := map[string]any{
		"kind":     recipe["protocol_kind"],
		"case_ids": orders[0],
	}
	if asString(protocol["kind"]) == "duration" {
		for _, key := range []string{
			"duration_seconds", "max_requests", "window_seconds",
			"min_completed_per_case_per_window", "drain_timeout_seconds",
		} {
			protocol[key] = recipe[key]
		}
	}

	asMap(cfg["bundle"])["path"] = "bundle.json"
	cfgSHA, err := canonicalDigest(cfg)
	if err != nil {
		return nil, err
	}
	bundleSHA, err := canonicalDigest(bundle)
	if err != nil {
		return nil, err
	}

	workload := map[string]any{
		"workload_id":        "reproduced-workload",
		"protocol":           protocol,
		"repeat_case_orders": orders,
		"config":             map[string]any{"path": "config.json", "sha256": cfgSHA},
		"bundle":             map[string]any{"path": "bundle.json", "sha256": bundleSHA},
	}
	for _, k := range []string{
		"purpose", "repeats", "timeout_seconds", "overhead_budget_seconds",
		"input_target_tokens", "output_budget_tokens",
	} {
		workload[k] = deepCopyValue(recipe[k])
	}
	if tol, exists := recipe["input_tolerance_tokens"]; exists {
		workload["input_tolerance_tokens"] = deepCopyValue(tol)
	}
	if posRows := asMapSlice(recipe["position_cases"]); len(posRows) > 0 {
		positions := make([]any, len(posRows))
		for i, row := range posRows {
			pos := deepCopyMap(row)
			rawIdx := pos["bundle_index"]
			delete(pos, "bundle_index")
			idx, ok := strictInt(rawIdx)
			if !ok || idx < 0 || idx >= int64(len(bundleCases)) {
				return nil, evidence.NewEvidenceError("public_case_index_invalid")
			}
			caseSHA, err := canonicalDigest(bundleCases[idx])
			if err != nil {
				return nil, err
			}
			cid, err := resolveCaseID(map[string]any{
				"bundle_index": idx,
				"case_sha256":  caseSHA,
			})
			if err != nil {
				return nil, err
			}
			pos["case_id"] = cid
			positions[i] = pos
		}
		workload["position_cases"] = positions
	}

	experiment := map[string]any{
		"schema_version":      int64(config.SchemaVersion),
		"experiment_id":       asString(candidate["candidate_id"]) + "-reproduction",
		"name":                "Public candidate selected workload reproduction",
		"definition_versions": deepCopyValue(reproduction["definitions"]),
		"execution":           fixedSerialExecution(),
		"comparison":          map[string]any{"mode": "side-by-side", "factor": nil},
		"budget":              deepCopyValue(reproduction["budget"]),
		"workloads":           []any{workload},
	}
	for _, k := range []string{"performance_environment", "capacity_stop", "goodput_thresholds"} {
		if v, exists := reproduction[k]; exists {
			experiment[k] = deepCopyValue(v)
		}
	}
	if safety, exists := reproduction["safety"]; exists && safety != nil {
		experiment["safety"] = deepCopyValue(safety)
	}

	if _, err := config.CompilePlan(experiment); err != nil {
		return nil, err
	}

	resolvedPub, err := evidence.ResolvePath(publicDir)
	if err != nil {
		return nil, err
	}
	if err := evidence.NewOutput(outDir, []string{resolvedPub, filepath.Dir(loaded.Source)}); err != nil {
		return nil, err
	}
	inputsDir := evidence.JoinRaw(outDir, "input")
	if err := os.Mkdir(inputsDir, 0o755); err != nil {
		return nil, err
	}
	for _, item := range []struct {
		name string
		val  map[string]any
	}{
		{"config", cfg},
		{"bundle", bundle},
		{"experiment", experiment},
	} {
		raw, err := canonicaljson.MarshalCompact(item.val)
		if err != nil {
			return nil, err
		}
		if err := evidence.AtomicBytes(evidence.JoinRaw(inputsDir, item.name+".json"), raw); err != nil {
			return nil, err
		}
	}

	plan, err := config.WritePlan(
		evidence.JoinRaw(inputsDir, "experiment.json"),
		evidence.JoinRaw(outDir, "frozen"),
		"",
	)
	if err != nil {
		return nil, err
	}

	manifestPath, err := evidence.LocalFile(publicDir, "manifest.json")
	if err != nil {
		return nil, err
	}
	manifestSHA, _, err := evidence.SHA256File(manifestPath)
	if err != nil {
		return nil, err
	}
	lineage := map[string]any{
		"candidate_id":           candidate["candidate_id"],
		"public_manifest_sha256": manifestSHA,
		"source_execution":       deepCopyValue(reproduction["plan_execution"]),
		"plan_sha256":            plan["plan_sha256"],
		"scope":                  "all repeats of the selected workload; not other workloads from source experiment",
		"generation_requests":    0,
		"limitations":            publicPlanLimitations(),
	}
	lineageBytes, err := canonicaljson.MarshalCompact(lineage)
	if err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytes(evidence.JoinRaw(outDir, "reproduction.json"), lineageBytes); err != nil {
		return nil, err
	}
	return lineage, nil
}
