package analysis

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func roundtripStrict(t *testing.T, v any) (any, []byte) {
	t.Helper()
	raw, err := canonicaljson.Marshal(v, canonicaljson.Options{})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	return parsed, raw
}

func assertCanonicalEqual(t *testing.T, label string, gotVal any, wantBytes []byte) {
	t.Helper()
	gotBytes, err := canonicaljson.Marshal(gotVal, canonicaljson.Options{TrailingNewline: true})
	if err != nil {
		t.Fatalf("%s: marshal value: %v", label, err)
	}
	if bytes.Equal(gotBytes, wantBytes) {
		return
	}
	var gotPretty, wantPretty bytes.Buffer
	_ = json.Indent(&gotPretty, gotBytes, "", "  ")
	_ = json.Indent(&wantPretty, wantBytes, "", "  ")
	t.Fatalf("%s: canonical JSON mismatch\n--- GOT ---\n%s\n--- WANT ---\n%s", label, gotPretty.String(), wantPretty.String())
}

func assertCanonicalValid(t *testing.T, label string, val any) {
	t.Helper()
	if _, err := canonicaljson.MarshalCompact(val); err != nil {
		t.Fatalf("%s: canonicaljson.MarshalCompact failed: %v", label, err)
	}
}

func asInt64(v any) int64 {
	n, _ := strictInt(v)
	return n
}

func asStringSlice(v any) []string {
	switch xs := v.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func cloneAnyTest(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneAnyTest(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneAnyTest(val)
		}
		return out
	case []string:
		out := make([]string, len(x))
		copy(out, x)
		return out
	default:
		return v
	}
}

func loadValidAnalysisConfig(t *testing.T, bundlePath, bundleVersion string) map[string]any {
	t.Helper()
	src := filepath.Join(repoRoot(t), "internal", "config", "testdata", "valid.toml")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read valid.toml: %v", err)
	}
	text := strings.Replace(string(raw), `path = "../contracts/bundle.valid.json"`, `path = "`+filepath.ToSlash(bundlePath)+`"`, 1)
	text = strings.Replace(text, `version = "fixture-v1"`, `version = "`+bundleVersion+`"`, 1)
	staged := filepath.Join(t.TempDir(), "valid.toml")
	if err := os.WriteFile(staged, []byte(text), 0o600); err != nil {
		t.Fatalf("write staged valid.toml: %v", err)
	}
	cfg, err := config.LoadConfig(staged)
	if err != nil {
		t.Fatalf("LoadConfig(staged valid.toml): %v", err)
	}
	return cfg
}

func copyDirTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Fatalf("copyDirTree(%s -> %s): %v", src, dst, err)
	}
}

func makeTestScore(cat, qState string, opts map[string]any) map[string]any {
	s := map[string]any{
		"schema_version":     3,
		"category":           cat,
		"scorer_id":          cat + ".phase2.v3",
		"scorer_version":     "phase2.v3",
		"scorer_sha256":      strings.Repeat("b", 64),
		"quality_state":      qState,
		"format_ok":          true,
		"content_ok":         qState == "pass",
		"json_parse_ok":      nil,
		"schema_ok":          nil,
		"rule_results":       []any{},
		"field_results":      []any{},
		"constraint_results": []any{},
		"expected_label":     nil,
		"predicted_label":    nil,
		"explanation":        "ok",
		"reason":             nil,
	}
	for k, v := range opts {
		s[k] = v
	}
	return s
}

func sampleRun(defVer string) map[string]any {
	return map[string]any{
		"origin":   "measured",
		"run_id":   "run-1",
		"trial_id": "trial-1",
		"definition_versions": map[string]any{
			"measurement": defVer,
			"scoring":     defVer,
			"comparison":  "phase2.v1",
		},
	}
}

func sampleEvidence() []map[string]any {
	return []map[string]any{
		{"path": "events.jsonl", "sha256": strings.Repeat("a", 64)},
	}
}
