package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

func buildParityBatches(t *testing.T) map[string]string {
	t.Helper()
	base, err := evidence.ResolvePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const tpl = "fixture-template"
	tSHA := evidence.SHA256Bytes([]byte(tpl))
	bSHA := strings.Repeat("1", 64)
	sSHA := strings.Repeat("2", 64)

	w := filepath.Join(base, "w")
	_ = os.MkdirAll(w, 0o755)
	speedBytes, err := bundles.BundleBytes("zh-context-speed")
	if err != nil {
		t.Fatal(err)
	}
	sb := filepath.Join(w, "b.json")
	_ = os.WriteFile(sb, speedBytes, 0o600)
	speedBnd, err := bundles.ValidateBundleBytes(speedBytes)
	if err != nil {
		t.Fatal(err)
	}
	c := loadValidAnalysisConfig(t, sb, asString(speedBnd["version"]))
	c["schema_version"] = evidence.SchemaVersion
	c["generation"] = config.ContextSpeedGeneration()
	model := asMap(c["model"])
	model["template_sha256"] = tSHA
	model["display_name"] = "parity-speed-model"
	eng := asMap(c["engine"])
	eng["binary_sha256"] = bSHA
	eng["startup_args"] = []any{"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "-m", model["local_path"], "-c", "65536", "-np", "1", "--reasoning", "off"}
	cond := asMap(c["conditions"])
	cond["context_size"] = int64(65536)
	cond["slots"] = int64(1)
	cond["cache_policy"] = "disabled"
	cond["model_loaded"] = true
	ex := asMap(c["execution"])
	ex["repeats"] = int64(1)
	ex["concurrency"] = int64(1)
	ex["warmup_count"] = int64(0)
	ex["order"] = "fixed"
	ex["timeout_seconds"] = int64(3)
	asMap(c["output"])["root"] = w
	exp, err := config.ContextSpeedExperiment(c, speedBnd, "")
	if err != nil {
		t.Fatalf("ContextSpeedExperiment: %v", err)
	}
	sp := freezeAnalysisPlan(t, exp, c, speedBnd, filepath.Join(w, "s"), filepath.Join(base, "sp"), w)

	mk := func(name string, n int, sealLast, gap bool) string {
		bdir := filepath.Join(base, name)
		frozen := openPureBatch(t, bdir, sp, sSHA)
		wid := asString(asMapSlice(asMap(frozen.Plan["experiment"])["workloads"])[0]["workload_id"])
		ps := []float64{380.0, 400.0, 420.0, 410.0, 390.0}
		ds := []float64{480.0, 500.0, 520.0, 510.0, 490.0}
		for i := range n {
			cn := 0
			if gap && i == 0 {
				cn = 20
			}
			emitAnalysisSpeedRun(t, bdir, frozen.Plan, frozen.Workloads[wid], i, tpl, tSHA, bSHA, sealLast || i < n-1, cn, ps[i], ds[i])
		}
		return bdir
	}

	comp := mk("complete", 5, true, false)
	part := mk("partial", 2, true, false)
	unseal := mk("unsealed", 5, false, false)
	gaps := mk("gaps", 5, true, true)

	corr := filepath.Join(base, "corrupt")
	copyDirTree(t, comp, corr)
	_ = os.WriteFile(filepath.Join(corr, "runs", "speed-run-0", "events.jsonl"), []byte("bad\n"), 0o600)

	unsup := filepath.Join(base, "unsupported")
	copyDirTree(t, comp, unsup)
	rawBatch, _ := os.ReadFile(filepath.Join(unsup, "batch.json"))
	parsedBatch, _ := canonicaljson.ParseStrict(rawBatch)
	bm := parsedBatch.(map[string]any)
	bm["schema_version"] = int64(2)
	b2, _ := canonicaljson.MarshalCompact(bm)
	_ = os.WriteFile(filepath.Join(unsup, "batch.json"), b2, 0o600)

	// Non-speed ordinary batch.
	ow := filepath.Join(base, "ow")
	_ = os.MkdirAll(ow, 0o755)
	smokeRaw, _ := bundles.BundleBytes("zh-smoke")
	smokeBnd, _ := bundles.ValidateBundleBytes(smokeRaw)
	smokeBnd["cases"] = smokeBnd["cases"].([]any)[:1]
	delete(smokeBnd, "review_records")
	sh, _ := bundles.ContentHash(smokeBnd)
	smokeBnd["review_records"] = []any{map[string]any{"reviewer": "fixture", "reviewed_at": "2026-12-08", "content_sha256": sh, "conclusion": "approved"}}
	obPath := filepath.Join(ow, "smoke.json")
	obBytes, _ := canonicaljson.MarshalCompact(smokeBnd)
	_ = os.WriteFile(obPath, obBytes, 0o600)
	oc := loadValidAnalysisConfig(t, obPath, asString(smokeBnd["version"]))
	oc["schema_version"] = evidence.SchemaVersion
	asMap(oc["generation"])["seed_support"] = "supported"
	asMap(oc["conditions"])["cache_policy"] = "disabled"
	asMap(oc["conditions"])["model_loaded"] = true
	asMap(oc["output"])["root"] = ow
	oSingle, err := config.CompileSinglePlan(oc, smokeBnd, "")
	if err != nil {
		t.Fatal(err)
	}
	op := freezeAnalysisPlan(t, asMap(oSingle["experiment"]), oc, smokeBnd, filepath.Join(ow, "stg"), filepath.Join(base, "op"), ow)
	ns := filepath.Join(base, "non_speed")
	oFrozen := openPureBatch(t, ns, op, sSHA)
	owid := asString(asMapSlice(asMap(oFrozen.Plan["experiment"])["workloads"])[0]["workload_id"])
	oc2 := cloneAnyTest(oFrozen.Workloads[owid].Config).(map[string]any)
	ob2 := cloneAnyTest(oFrozen.Workloads[owid].Bundle).(map[string]any)
	oc2Bytes, _ := canonicaljson.MarshalCompact(oc2)
	oExp := asMap(oFrozen.Plan["experiment"])
	oTID := asString(asMapSlice(oFrozen.Plan["trials"])[0]["trial_id"])
	ost, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: filepath.Join(ns, "runs"), RunID: "ord-run-0",
		RunMeta: map[string]any{
			"kind": "run", "execution_mode": "experiment", "origin": "measured",
			"schema_version": evidence.SchemaVersion, "run_id": "ord-run-0",
			"experiment_id": oExp["experiment_id"], "trial_id": oTID, "plan_sha256": oFrozen.Plan["plan_sha256"],
			"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0",
			"tool_source_sha256": sSHA, "definition_versions": oExp["definition_versions"],
			"resumed_case_ids": []any{}, "diagnostic": false,
		},
		Plan: oFrozen.Plan, Selection: map[string]any{
			"schema_version": evidence.SchemaVersion, "run_id": "ord-run-0", "trial_id": oTID,
			"case_ids": []any{asMapSlice(ob2["cases"])[0]["case_id"]}, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
			"parent_events_sha256": nil,
		},
		Config: oc2, Bundle: ob2, ConfigSourceBytes: oc2Bytes, ConfigSourceMediaType: "application/json",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = ost.Observe("service_binding", "prepare", "", map[string]any{
		"schema_version": evidence.SchemaVersion, "source": "frozen_configuration",
		"previous_endpoint": oc2["endpoint"], "effective_endpoint": oc2["endpoint"],
	})
	_ = ost.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": int64(1_000_000_000), "data": map[string]any{"reason": "plan_finished"}})
	_, _ = ost.Seal(evidence.TrialSealOptions{})
	_ = ost.Close()

	diag := mk("diag", 1, true, false)
	_ = os.WriteFile(filepath.Join(diag, "runs", "stray.txt"), []byte("x"), 0o600)
	copyDirTree(t, filepath.Join(diag, "runs", "speed-run-0"), filepath.Join(diag, "runs", "zz-dup"))
	bad := filepath.Join(diag, "runs", "zz-broken")
	copyDirTree(t, filepath.Join(diag, "runs", "speed-run-0"), bad)
	_ = os.WriteFile(filepath.Join(bad, "events.jsonl"), []byte("bad\n"), 0o600)

	return map[string]string{
		"complete": comp, "partial": part, "unsealed": unseal, "gaps": gaps,
		"corrupt": corr, "unsupported": unsup, "non_speed": ns, "diag": diag,
	}
}
