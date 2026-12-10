package core

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/internal/bundles"
	iyconfig "inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
	"inferyard/studio/internal/inferyard"
)

type jsonObj = map[string]any

const (
	synthSpeedTemplate = "fixture-template"
	synthSpeedUTC      = "2026-12-10T00:00:00Z"
	synthSpeedCaseID   = "context-speed-64k"
)

func synthHex(ch string) string { return strings.Repeat(ch, 64) }

func mustParseObj(t *testing.T, raw string) jsonObj {
	t.Helper()
	v, err := canonicaljson.ParseStrict([]byte(raw))
	must(t, err)
	return v.(jsonObj)
}

func mustDigest(t *testing.T, v any) string {
	t.Helper()
	dig, err := canonicaljson.Digest(v, true)
	must(t, err)
	return dig
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(v)
	must(t, err)
	return raw
}

func newNoCLISpeedService(t *testing.T) (*Service, string, string) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	ws, err := canonical(t.TempDir())
	must(t, err)
	results := filepath.Join(ws, "results")
	mustMkdir(t, results)
	s, err := New(context.Background(), Options{
		SettingsPath: filepath.Join(ws, "settings.json"),
		Execute: func(context.Context, string, ...string) (inferyard.Execution, error) {
			panic("ReadContextSpeed must not invoke CLI Execute")
		},
	})
	must(t, err)
	s.settings.WorkspaceRoot = &ws
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return s, ws, results
}

func synthDefVersions() jsonObj {
	return jsonObj{"measurement": "phase2.v1", "scoring": scoring.ScorerVersion, "comparison": "phase2.v1"}
}

func synthSpeedConfig(t *testing.T, stageDir string) jsonObj {
	t.Helper()
	modelPath := filepath.Join(stageDir, "fixture.gguf")
	cfg := mustParseObj(t, `{
		"schema_version":3,
		"device":{"id":"LAB-LOCAL-001","client_position":"same_host_native"},
		"model":{"display_name":"pure-go-speed-model","repo":"fixture/local","revision":"fixture-v1","packing":"fixture"},
		"engine":{"adapter":"prism_llama_server_v1","release":"fixture","backend":"cpu"},
		"endpoint":{"url":"http://127.0.0.1:8080","server_pid":12345,"process_start_ticks":67890},
		"bundle":{"path":"bundle.json"},
		"conditions":{"context_size":65536,"threads":6,"threads_batch":6,"slots":1,"cache_policy":"disabled","ac_online":true,"profile":"balanced","governor":"powersave","epp":"balance_performance","model_loaded":true,"background_load":"synthetic"},
		"execution":{"repeats":1,"concurrency":1,"warmup_count":0,"order":"fixed","timeout_seconds":3},
		"output":{}
	}`)
	m, e := cfg["model"].(jsonObj), cfg["engine"].(jsonObj)
	m["local_path"], m["template_path"], m["template_sha256"] = modelPath, filepath.Join(stageDir, "fixture.jinja"), evidence.SHA256Bytes([]byte(synthSpeedTemplate))
	e["binary_path"], e["binary_sha256"], e["runtime_library_manifest"] = filepath.Join(stageDir, "fixture-server"), synthHex("1"), filepath.Join(stageDir, "fixture-libs.json")
	e["startup_args"] = []any{"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "-m", modelPath, "-c", "65536", "-np", "1", "--reasoning", "off"}
	cfg["bundle"].(jsonObj)["version"] = iyconfig.ContextSpeedBundleVersion
	cfg["generation"], cfg["output"].(jsonObj)["root"] = iyconfig.ContextSpeedGeneration(), stageDir
	return cfg
}

func freezeBatchPlan(t *testing.T, batchDir, bundleName, expID, profile, workloadID, purpose, caseID string, repeats int64, mutateCfg func(jsonObj, jsonObj)) (jsonObj, *iyconfig.FrozenPlan) {
	t.Helper()
	stageDir := t.TempDir()
	bndRaw, err := bundles.BundleBytes(bundleName)
	must(t, err)
	bndDoc := mustParseObj(t, string(bndRaw))
	if caseID == "" {
		caseID = bndDoc["cases"].([]any)[0].(jsonObj)["case_id"].(string)
	}
	mustWriteFile(t, filepath.Join(stageDir, "bundle.json"), bndRaw, 0o600)
	rawCfg := synthSpeedConfig(t, stageDir)
	if mutateCfg != nil {
		mutateCfg(rawCfg, bndDoc)
	}
	cfg, err := iyconfig.NormalizeConfig(rawCfg, stageDir)
	must(t, err)
	cfg["bundle"].(jsonObj)["path"] = "bundle.json"
	cfgSHA := writeCanonicalFixtureJSON(t, filepath.Join(stageDir, "config.json"), cfg)
	exp := mustParseObj(t, `{"schema_version":3,"execution":{"order":"fixed","seed":null,"concurrency":1,"automatic_retries":0,"service_transition":"operator_verified"},"comparison":{"mode":"model","factor":null},"budget":{"max_wall_seconds":600,"min_disk_bytes":1024,"min_available_memory_bytes":1024}}`)
	wl := mustParseObj(t, `{"output_budget_tokens":256,"timeout_seconds":3,"overhead_budget_seconds":100,"input_target_tokens":null}`)
	wl["workload_id"], wl["purpose"], wl["repeats"] = workloadID, purpose, repeats
	wl["protocol"] = jsonObj{"kind": "fixed", "case_ids": []any{caseID}}
	wl["config"], wl["bundle"] = jsonObj{"path": "config.json", "sha256": cfgSHA}, jsonObj{"path": "bundle.json", "sha256": evidence.SHA256Bytes(bndRaw)}
	exp["experiment_id"], exp["name"], exp["definition_versions"], exp["workloads"] = expID, "Synthetic "+workloadID, synthDefVersions(), []any{wl}
	exp["budget"].(jsonObj)["max_requests"] = repeats
	if profile != "" {
		exp["profile"], wl["output_mode"] = profile, "strict_fixed_length"
	}
	expPath := filepath.Join(stageDir, "experiment.json")
	writeCanonicalFixtureJSON(t, expPath, exp)
	plan, err := iyconfig.WritePlan(expPath, filepath.Join(batchDir, "frozen-plan"), stageDir)
	must(t, err)
	frozen, err := iyconfig.ReadFrozenPlan(filepath.Join(batchDir, "frozen-plan", "plan.json"))
	must(t, err)
	writeCanonicalFixtureJSON(t, filepath.Join(batchDir, "batch.json"), jsonObj{
		"schema_version": int64(3), "plan_sha256": plan["plan_sha256"].(string), "diagnostic": false, "tool_source_sha256": synthHex("2"),
	})
	mustMkdir(t, filepath.Join(batchDir, "runs"))
	return plan, frozen
}

func writeSyntheticSpeedBatch(t *testing.T, batchDir string, numRuns int) (string, []string) {
	t.Helper()
	plan, frozen := freezeBatchPlan(t, batchDir, "zh-context-speed", "exp-speed-pure-go", iyconfig.ContextSpeedProfile, "context-speed", "performance", synthSpeedCaseID, 5, nil)
	loaded := frozen.Workloads["context-speed"]
	pms, dms := []float64{380, 400, 420, 410, 390}, []float64{480, 500, 520, 510, 490}
	trials := plan["trials"].([]any)
	trialIDs := make([]string, len(trials))
	for i, rawTrial := range trials {
		trialIDs[i] = rawTrial.(jsonObj)["trial_id"].(string)
		if i < numRuns {
			writeSyntheticSpeedRun(t, filepath.Join(batchDir, "runs"), plan, loaded.Config, loaded.Bundle, trialIDs[i], i, pms[i], dms[i])
		}
	}
	return plan["plan_sha256"].(string), trialIDs
}

func writeSyntheticSpeedRun(t *testing.T, runsDir string, plan, cfg, bundle jsonObj, trialID string, idx int, pms, dms float64) {
	t.Helper()
	runID := fmt.Sprintf("speed-run-%d", idx)
	runDir := filepath.Join(runsDir, runID)
	mustMkdir(t, runDir)
	expID, planSHA := plan["experiment"].(jsonObj)["experiment_id"].(string), plan["plan_sha256"].(string)
	cfgRaw, bndRaw := mustMarshal(t, cfg), mustMarshal(t, bundle)
	runDoc := mustParseObj(t, `{"kind":"run","execution_mode":"experiment","origin":"measured","schema_version":3,"parent_run_id":null,"relation":"initial","tool_version":"0.0.49","resumed_case_ids":[],"diagnostic":false}`)
	runDoc["run_id"], runDoc["experiment_id"], runDoc["trial_id"], runDoc["plan_sha256"] = runID, expID, trialID, planSHA
	runDoc["tool_source_sha256"], runDoc["definition_versions"] = synthHex("2"), synthDefVersions()
	selDoc := jsonObj{
		"schema_version": int64(3), "run_id": runID, "trial_id": trialID, "case_ids": []any{synthSpeedCaseID},
		"scorer_sha256": scoring.ScorerHash(""), "config_sha256": evidence.SHA256Bytes(cfgRaw),
		"bundle_sha256": evidence.SHA256Bytes(bndRaw), "parent_events_sha256": nil,
	}
	doc := func(v jsonObj) jsonObj { return jsonObj{"payload": v, "sha256": mustDigest(t, v)} }
	writeCanonicalFixtureJSON(t, filepath.Join(runDir, "inputs.json"), jsonObj{
		"schema_version": int64(3), "evidence_layout_version": int64(2), "run_id": runID,
		"documents": jsonObj{"run": doc(runDoc), "plan": doc(plan), "selection": doc(selDoc), "config": doc(cfg), "bundle": doc(bundle)},
		"configuration_source": jsonObj{
			"media_type": "application/json", "encoding": "base64", "content": base64.StdEncoding.EncodeToString(cfgRaw),
			"sha256": evidence.SHA256Bytes(cfgRaw), "bytes": int64(len(cfgRaw)),
		},
		"configuration_source_missing_reason": nil,
	})
	writeSyntheticSpeedLogs(t, runDir, runID, expID, trialID, cfg, bundle, pms, dms)
	sealSyntheticRunDir(t, runDir, runID, expID, trialID)
}
