package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

const fixtureValidBundleJSON = `{
  "schema_version": 3,
  "bundle_id": "t01-fixture",
  "version": "fixture-v1",
  "language": "zh-CN",
  "license_note": "Original synthetic test cases; not the formal benchmark corpus.",
  "review_records": [],
  "answer_policy": {
    "instruction_newlines": "crlf_to_lf",
    "strip_line_edges": true,
    "ignore_empty_lines": true,
    "unicode_normalization": "none",
    "reasoning": "separate_channel_excluded_content_unchanged"
  },
  "cases": [
    {
      "case_id": "instruction-01",
      "category": "instruction",
      "prompt": "只回答：北京",
      "reference_answer": "北京",
      "rules": {
        "literal_contains": ["北京"],
        "literal_forbidden": ["上海"],
        "nonempty_line_count": 1
      }
    },
    {
      "case_id": "extraction-01",
      "category": "extraction",
      "prompt": "姓名为小明，年龄为12。仅返回name与age的JSON。",
      "reference_answer": "{\"name\":\"小明\",\"age\":12}",
      "rules": {
        "fields": {
          "name": {"type": "string", "value": "小明"},
          "age": {"type": "integer", "value": 12}
        },
        "allow_extra_fields": false
      }
    }
  ],
  "task_protocol": "quality"
}
`

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		return resolved
	}
	return tmp
}

func readValidTOMLFixture(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "internal", "config", "testdata", "valid.toml"))
	if err != nil {
		t.Fatalf("read internal/config/testdata/valid.toml: %v", err)
	}
	return string(raw)
}

func writeConfigParityBundle(t *testing.T, _ string, dstDir string) string {
	t.Helper()
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dstDir, "bundle.json")
	if err := os.WriteFile(dst, []byte(fixtureValidBundleJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func writeLegacyCandidateFixture(t *testing.T, root, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfigParityBundle(t, root, dir)
	raw := readValidTOMLFixture(t, root)
	text := strings.Replace(raw, `path = "../contracts/bundle.valid.json"`, `path = "bundle.json"`, 1)
	dst := filepath.Join(dir, "legacy.toml")
	if err := os.WriteFile(dst, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func minimalGGUFBytes() []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	key, val := "general.architecture", "llama"
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(key)))
	buf.WriteString(key)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(val)))
	buf.WriteString(val)
	return buf.Bytes()
}

func quoteConfigTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func mustCanonicalBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := canonicaljson.MarshalCompact(v)
	if err != nil {
		t.Fatalf("canonicaljson.MarshalCompact: %v", err)
	}
	return b
}

func mustWriteCanonicalJSON(t *testing.T, p string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, mustCanonicalBytes(t, v), 0o600); err != nil {
		t.Fatal(err)
	}
}

func cloneAnyJSON(t *testing.T, v any) any {
	t.Helper()
	raw := mustCanonicalBytes(t, v)
	out, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("cloneAnyJSON: %v", err)
	}
	return out
}

func cloneMapJSON(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	return cloneAnyJSON(t, m).(map[string]any)
}

func loadBaseFixtureConfig(t *testing.T, root string) *config.LoadedConfig {
	t.Helper()
	dir := canonicalTempDir(t)
	cfgPath := writeLegacyCandidateFixture(t, root, dir)
	loaded, err := config.LoadConfigWithBundle(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigWithBundle(%s): %v", cfgPath, err)
	}
	return loaded
}

func openFixtureJournal(
	t *testing.T,
	outputRoot string,
	plan map[string]any,
	trialIdx int,
	cfg, bundle map[string]any,
	runID, execMode string,
) *evidence.TrialJournal {
	t.Helper()
	trials := plan["trials"].([]any)
	trial := trials[trialIdx].(map[string]any)
	exp := plan["experiment"].(map[string]any)
	cfgCopy := cloneMapJSON(t, cfg)
	bndCopy := cloneMapJSON(t, bundle)
	cfgRaw := mustCanonicalBytes(t, cfgCopy)
	cfgSHA, _ := canonicaljson.Digest(cfgCopy, true)
	bndSHA, _ := canonicaljson.Digest(bndCopy, true)
	caseOrder := []any{}
	if rawOrder, ok := trial["case_order"].([]any); ok {
		caseOrder = rawOrder
	}
	j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: outputRoot,
		RunID:      runID,
		RunMeta: map[string]any{
			"schema_version":      int64(evidence.SchemaVersion),
			"run_id":              runID,
			"kind":                "run",
			"execution_mode":      execMode,
			"origin":              "measured",
			"experiment_id":       exp["experiment_id"],
			"trial_id":            trial["trial_id"],
			"plan_sha256":         plan["plan_sha256"],
			"parent_run_id":       nil,
			"relation":            "initial",
			"tool_version":        version,
			"tool_source_sha256":  strings.Repeat("2", 64),
			"definition_versions": exp["definition_versions"],
			"resumed_case_ids":    []any{},
			"diagnostic":          false,
		},
		Plan: plan,
		Selection: map[string]any{
			"schema_version":       int64(evidence.SchemaVersion),
			"run_id":               runID,
			"trial_id":             trial["trial_id"],
			"case_ids":             caseOrder,
			"scorer_sha256":        scoring.ScorerHash(scoring.ScorerVersion),
			"config_sha256":        cfgSHA,
			"bundle_sha256":        bndSHA,
			"parent_events_sha256": nil,
		},
		Config:                cfgCopy,
		Bundle:                bndCopy,
		ConfigSourceBytes:     cfgRaw,
		ConfigSourceMediaType: "application/json",
	})
	if err != nil {
		t.Fatalf("OpenTrialJournal(%s): %v", runID, err)
	}
	return j
}

func freezeExperimentPlanFixture(t *testing.T, exp, cfg, bnd map[string]any, stgDir, planDir, srcDir string) string {
	t.Helper()
	c := cloneMapJSON(t, cfg)
	c["bundle"].(map[string]any)["path"] = "b.json"
	cr := mustCanonicalBytes(t, c)
	br := mustCanonicalBytes(t, bnd)
	if err := os.MkdirAll(stgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stgDir, "c.json"), cr, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stgDir, "b.json"), br, 0o600); err != nil {
		t.Fatal(err)
	}
	expCopy := cloneMapJSON(t, exp)
	wl := expCopy["workloads"].([]any)[0].(map[string]any)
	wl["config"] = map[string]any{"path": "c.json", "sha256": evidence.SHA256Bytes(cr)}
	wl["bundle"] = map[string]any{"path": "b.json", "sha256": evidence.SHA256Bytes(br)}
	ef := filepath.Join(stgDir, "e.json")
	mustWriteCanonicalJSON(t, ef, expCopy)
	if _, err := config.WritePlan(ef, planDir, srcDir); err != nil {
		t.Fatalf("WritePlan(%s): %v", planDir, err)
	}
	return filepath.Join(planDir, "plan.json")
}
