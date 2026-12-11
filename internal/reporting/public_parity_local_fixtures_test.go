package reporting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

func buildPublicLocalRun(t *testing.T, base, root, bundlePath string, bundleDoc map[string]any) string {
	t.Helper()
	cases := bundleDoc["cases"].([]any)
	cfg, _ := loadValidReportingConfig(t, bundlePath, asString(bundleDoc["version"]))
	cfg["schema_version"] = evidence.SchemaVersion
	cfg["definition"] = config.LocalConfigDefinition
	asMap(cfg["bundle"])["path"] = bundlePath
	asMap(cfg["bundle"])["version"] = bundleDoc["version"]
	cfg["model"] = map[string]any{"display_name": "Local", "repo": "local", "revision": "frozen", "kind": "directory", "local_path": filepath.Join(base, "lm"), "packing": "4bit", "template_path": filepath.Join(base, "lt.jinja"), "template_sha256": strings.Repeat("3", 64)}
	cfg["engine"] = map[string]any{"adapter": "local_openai_v1", "family": "mlx-lm", "backend": "metal", "installation_path": filepath.Join(base, "rt.json"), "installation_sha256": strings.Repeat("4", 64), "startup_args": []any{"-I", "-B", "/srv.py", "--model", "/m"}, "working_directory": base, "environment": map[string]any{"PYTHONDONTWRITEBYTECODE": "1", "HF_HUB_OFFLINE": "1", "TRANSFORMERS_OFFLINE": "1"}, "served_model": "formal-local"}
	cfg["generation"] = map[string]any{"temperature": int64(0), "max_tokens": int64(512)}
	cond := asMap(cfg["conditions"])
	delete(cond, "threads")
	delete(cond, "threads_batch")
	delete(cond, "slots")
	cond["cache_policy"] = "unknown"
	cond["ac_online"] = true
	cond["model_loaded"] = true
	cfg["safety"] = map[string]any{"interval_seconds": 0.5, "check_environment": true}
	asMap(cfg["output"])["root"] = root
	plan, err := config.CompileSinglePlan(cfg, bundleDoc, "")
	if err != nil {
		t.Fatal(err)
	}
	exp := asMap(plan["experiment"])
	tid := asString(asMapSlice(plan["trials"])[0]["trial_id"])
	caseIDs := make([]any, len(cases))
	for i, rc := range cases {
		caseIDs[i] = rc.(map[string]any)["case_id"]
	}
	cfgBytes, _ := canonicaljson.MarshalCompact(cfg)
	j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: root, RunID: "local-engine-sealed",
		RunMeta: map[string]any{
			"kind": "run", "execution_mode": "single", "origin": "measured",
			"schema_version": evidence.SchemaVersion, "run_id": "local-engine-sealed",
			"experiment_id": exp["experiment_id"], "trial_id": tid, "plan_sha256": plan["plan_sha256"],
			"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0-test",
			"tool_source_sha256": strings.Repeat("c", 64), "definition_versions": exp["definition_versions"],
			"resumed_case_ids": []any{}, "diagnostic": false,
		},
		Plan: plan, Selection: map[string]any{"schema_version": evidence.SchemaVersion, "run_id": "local-engine-sealed", "trial_id": tid, "case_ids": caseIDs, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion), "parent_events_sha256": nil},
		Config: cfg, Bundle: bundleDoc, ConfigSourceBytes: cfgBytes, ConfigSourceMediaType: "application/json",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	_ = j.Observe("environment", "start", "", publicSyntheticEnv())
	_ = j.Observe("environment", "end", "", publicSyntheticEnv())
	_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": int64(1_000_000_000), "data": map[string]any{"reason": "user_cancelled"}})
	_, _ = j.Seal(evidence.TrialSealOptions{})
	return j.Dir()
}

func snapshotDirBytes(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = raw
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotDirBytes(%s): %v", root, err)
	}
	return out
}
