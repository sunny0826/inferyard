package reporting

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func loadBaseOverheadInputs(t *testing.T, root, modelName string) (cfg, bundle, plan map[string]any, rawTOML []byte) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}
	coreBytes, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatalf("BundleBytes(zh-core): %v", err)
	}
	coreAny, err := canonicaljson.ParseStrict(coreBytes)
	if err != nil {
		t.Fatalf("parse zh-core: %v", err)
	}
	core := asMap(coreAny)
	var picked []any
	for _, cat := range []string{"qa", "extraction"} {
		for _, rc := range core["cases"].([]any) {
			if asString(asMap(rc)["category"]) == cat {
				picked = append(picked, cloneAnyTest(rc))
				break
			}
		}
	}
	bundle = cloneAnyTest(core).(map[string]any)
	bundle["schema_version"] = int64(evidence.SchemaVersion)
	bundle["cases"] = picked
	bndPath := filepath.Join(root, "fixture-bundle.json")
	bndBytes := writeCanonicalFile(t, bndPath, bundle)

	cfg, rawTOML = loadValidReportingConfig(t, bndPath, asString(bundle["version"]))
	cfg["schema_version"] = int64(evidence.SchemaVersion)
	asMap(cfg["model"])["display_name"] = modelName
	asMap(cfg["generation"])["seed_support"] = "supported"
	cond := asMap(cfg["conditions"])
	cond["cache_policy"] = "disabled"
	cond["model_loaded"] = true
	cond["require_epp_match"] = false
	asMap(cfg["output"])["root"] = root
	asMap(cfg["telemetry"])["interval_ms"] = int64(100)

	cfgBytes, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		t.Fatalf("marshal cfg: %v", err)
	}
	caseIDs := make([]any, len(picked))
	for i, rc := range picked {
		caseIDs[i] = asMap(rc)["case_id"]
	}
	outCfg := asMap(cfg["output"])
	exp := map[string]any{
		"schema_version":      int64(evidence.SchemaVersion),
		"experiment_id":       "exp-parity-01",
		"name":                "Parity overhead fixture",
		"definition_versions": config.DefaultDefinitionVersions(),
		"execution":           config.FixedSerialExecution(),
		"comparison":          map[string]any{"mode": "side-by-side", "factor": nil},
		"performance_environment": map[string]any{
			"max_external_cpu_percent":      50.0,
			"max_external_interval_seconds": 10.0,
		},
		"budget": map[string]any{
			"max_requests":               int64(100),
			"max_wall_seconds":           int64(3600),
			"min_disk_bytes":             outCfg["min_disk_bytes"],
			"min_available_memory_bytes": outCfg["min_available_memory_bytes"],
		},
		"workloads": []any{map[string]any{
			"workload_id":             "w1",
			"purpose":                 "performance",
			"config":                  map[string]any{"path": "config.frozen.json", "sha256": evidence.SHA256Bytes(cfgBytes)},
			"bundle":                  map[string]any{"path": "bundle.json", "sha256": evidence.SHA256Bytes(bndBytes)},
			"protocol":                map[string]any{"kind": "fixed", "case_ids": caseIDs},
			"repeats":                 int64(1),
			"input_target_tokens":     nil,
			"output_budget_tokens":    asMap(cfg["generation"])["max_tokens"],
			"timeout_seconds":         asMap(cfg["execution"])["timeout_seconds"],
			"overhead_budget_seconds": 10.0,
		}},
	}
	plan, err = config.CompilePlan(exp)
	if err != nil {
		t.Fatalf("CompilePlan: %v", err)
	}
	return cfg, bundle, plan, rawTOML
}

func overheadCPURow(ep map[string]any, startNS, endNS int64, phase string, reqID any, hostBusy, hostIdle, svcTicks int64) map[string]any {
	return map[string]any{
		"source":                 "linux.proc.host_minus_bound_pid.v1",
		"read_started_ns":        startNS,
		"read_finished_ns":       endNS,
		"server_pid":             ep["server_pid"],
		"process_start_ticks":    ep["process_start_ticks"],
		"boot_id":                extBootID,
		"clock_ticks_per_second": int64(100),
		"host_ticks":             []any{hostBusy, int64(0), int64(0), hostIdle, int64(0), int64(0), int64(0), int64(0)},
		"service_ticks":          svcTicks,
		"missing_reason":         nil,
		"phase":                  phase,
		"request_id":             reqID,
	}
}

func makeOverheadDir(
	t *testing.T,
	out string,
	cfg, bundle, plan map[string]any,
	rawTOML []byte,
	kindVer int,
	tol float64,
	extras bool,
	onDur, tCursor int64,
) (string, int64) {
	t.Helper()
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", out, err)
	}
	cfgSHA, _ := canonicalDigest(cfg)
	bndSHA, _ := canonicalDigest(bundle)
	intervalMS, _ := strictInt(asMap(cfg["telemetry"])["interval_ms"])
	caseIDs := make([]string, len(bundle["cases"].([]any)))
	for i, rc := range bundle["cases"].([]any) {
		caseIDs[i] = asString(asMap(rc)["case_id"])
	}
	pOpts := FreezeOverheadProtocolOptions{
		CaseIDs: caseIDs, IntervalMS: intervalMS, ToleranceRatio: tol, MaxWallSeconds: 60.0,
		ConfigSHA256: cfgSHA, BundleSHA256: bndSHA, ToolSourceSHA256: extToolSHA,
		CommonObserver: kindVer == 2, BoundaryObserver: kindVer == 3,
	}
	if extras {
		pOpts.FirstEventToleranceRatio = 0.2
		pOpts.EngineRateToleranceRatio = 0.2
		pOpts.BlockGapToleranceMS = 5.0
	}
	proto, err := FreezeOverheadProtocol(pOpts)
	if err != nil {
		t.Fatalf("FreezeOverheadProtocol(v%d): %v", kindVer, err)
	}
	writeCanonicalFile(t, filepath.Join(out, "protocol.json"), proto)

	trials := make([]map[string]any, 0, len(OverheadOrder))
	for idx, mode := range OverheadOrder {
		isOn := mode == "on"
		coll := "resource_off"
		if isOn {
			coll = "linux-resource.v2"
		} else if kindVer == 2 {
			coll = "environment-only.v1"
		} else if kindVer == 3 {
			coll = "boundary-only.v1"
		}
		dur := int64(50_000_000)
		firstOff := int64(2_000_000)
		predMS := 40.0
		blockStep := int64(1_000_000)
		if isOn {
			dur = onDur
			firstOff = 2_050_000
			predMS = 40.5
			blockStep = 1_050_000
		}
		armDir, nextCur := buildOverheadTrial(t, filepath.Join(out, fmt.Sprintf("%02d-%s", idx+1, mode)), fmt.Sprintf("ov%d-%d-%s", kindVer, idx+1, mode), cfg, bundle, plan, rawTOML, overheadTrialOpts{
			t0: tCursor, durNS: dur, collectorID: coll,
			withSamples: isOn, withObserver: kindVer == 2, withBoundary: kindVer == 3,
			withPeriodic: isOn || kindVer == 2, firstOff: firstOff, predMS: predMS, blockStepNS: blockStep,
		})
		tCursor = nextCur
		td, err := analysis.ReadTrial(armDir, analysis.ReadTrialOptions{})
		if err != nil {
			t.Fatalf("ReadTrial(%s): %v", armDir, err)
		}
		rel, _ := filepath.Rel(out, armDir)
		mSHA, _, err := evidence.SHA256File(filepath.Join(armDir, "manifest.json"))
		if err != nil {
			t.Fatalf("sha256 manifest(%s): %v", armDir, err)
		}
		reqs := make([]any, len(td.Requests))
		for i, r := range td.Requests {
			reqs[i] = OverheadRequestProjection(r, extras, extras, extras)
		}
		trials = append(trials, map[string]any{
			"mode": mode, "protocol_sha256": proto["protocol_sha256"], "run_id": td.Run["run_id"],
			"completed": true, "path": filepath.ToSlash(rel), "manifest_sha256": mSHA, "requests": reqs,
		})
	}
	writeCanonicalFile(t, filepath.Join(out, "trials.json"), trials)
	res, err := AssessOverhead(proto, trials)
	if err != nil {
		t.Fatalf("AssessOverhead(v%d): %v", kindVer, err)
	}
	res["execution_exit_code"] = int64(0)
	res["elapsed_seconds"] = 1.0
	res["performance_comparison_eligible"] = false
	writeCanonicalFile(t, filepath.Join(out, "result.json"), res)
	return out, tCursor
}
