package reporting

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var efComparisonLimitations = []string{
	"diagnostic_only_no_performance_qualification",
	"client_timing_not_engine_compute_time",
	"endpoint_reported_tokens_not_independently_measured",
	"process_tree_rss_may_double_count_shared_pages_not_gpu_memory",
	"model_binding_does_not_prove_gpu_weight_residency",
	"effective_template_parameters_and_dependencies_not_fully_verified",
}

func efBuildComparison(runs []*efVerifiedRunData, sourceHashes []string) (map[string]any, error) {
	if err := efRequire(len(runs) == 2, "comparison_run_count"); err != nil {
		return nil, err
	}
	plan := runs[0].plan
	firstSrc := asMap(runs[0].run["service"])["measurement_source_sha256"]
	seen := make(map[string]bool, 2)
	for _, data := range runs {
		if err := efRequire(canonicalEqual(data.plan, plan), "comparison_plan_mismatch"); err != nil {
			return nil, err
		}
		engine := data.run["engine"].(string)
		if err := efRequire(!seen[engine], "duplicate_engine"); err != nil {
			return nil, err
		}
		seen[engine] = true
		curSrc := asMap(data.run["service"])["measurement_source_sha256"]
		if err := efRequire(curSrc == firstSrc, "comparison_measurement_source_mismatch"); err != nil {
			return nil, err
		}
	}
	sourceRuns := make([]map[string]any, len(sourceHashes))
	for i, h := range sourceHashes {
		sourceRuns[i] = map[string]any{
			"path":            fmt.Sprintf("sources/%d", i),
			"manifest_sha256": h,
		}
	}
	sides := make([]map[string]any, len(runs))
	for i, data := range runs {
		sides[i] = map[string]any{
			"source_index": i,
			"run":          data.run,
			"requests":     data.requests,
			"observations": efObservations(data.run, data.requests),
		}
	}
	return map[string]any{
		"schema_version":                   evidence.SchemaVersion,
		"definition":                       "engine_fit_comparison.v1",
		"diagnostic":                       true,
		"performance_comparison_qualified": false,
		"plan_id":                          plan["plan_id"],
		"model":                            plan["model"],
		"host":                             plan["host"],
		"source_runs":                      sourceRuns,
		"sides":                            sides,
		"limitations":                      efComparisonLimitations,
	}, nil
}

func efVerifiedComparison(
	ctx context.Context,
	root string,
	manifest map[string]any,
	blobs map[string][]byte,
) (map[string]any, []map[string]any, error) {
	savedDecoded, err := efDecodeJSONBytes(blobs["comparison.json"])
	if err != nil {
		return nil, nil, err
	}
	saved, ok := savedDecoded.(map[string]any)
	if err := efRequire(ok && saved != nil, "comparison_type"); err != nil {
		return nil, nil, err
	}
	refs, okRefs := saved["source_runs"].([]any)
	if err := efRequire(okRefs && len(refs) == 2, "comparison_sources"); err != nil {
		return nil, nil, err
	}
	sourceRoot, err := efRequireDirectory(evidence.JoinRaw(root, "sources"))
	if err != nil {
		return nil, nil, err
	}
	runs := make([]*efVerifiedRunData, 0, 2)
	hashes := make([]string, 0, 2)
	sourceManifests := make([]map[string]any, 0, 2)
	for i, rawRef := range refs {
		ref, err := efRequireFields(rawRef, []string{"path", "manifest_sha256"}, "source_reference")
		if err != nil {
			return nil, nil, err
		}
		if err := efRequire(ref["path"] == fmt.Sprintf("sources/%d", i), "unsafe_source_reference"); err != nil {
			return nil, nil, err
		}
		data, srcBlobs, err := efVerifiedRun(ctx, evidence.JoinRaw(sourceRoot, strconv.Itoa(i)), true, nil, nil)
		if err != nil {
			return nil, nil, err
		}
		digest := evidence.SHA256Bytes(srcBlobs["manifest.json"])
		if err := efRequire(ref["manifest_sha256"] == digest, "source_hash_mismatch"); err != nil {
			return nil, nil, err
		}
		runs = append(runs, data)
		hashes = append(hashes, digest)
		sourceManifests = append(sourceManifests, data.manifest)
	}
	rebuilt, err := efBuildComparison(runs, hashes)
	if err != nil {
		return nil, nil, err
	}
	savedBytes, errS := canonicaljson.MarshalCompact(saved)
	rebuiltBytes, errR := canonicaljson.MarshalCompact(rebuilt)
	if err := efRequire(errS == nil && errR == nil && bytes.Equal(savedBytes, rebuiltBytes), "comparison_rebuild_mismatch"); err != nil {
		return nil, nil, err
	}
	return rebuilt, sourceManifests, nil
}
