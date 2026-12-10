package analysis

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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

func runPython(t *testing.T, script string, stdin []byte) []byte {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyExe string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyExe = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyExe != "" {
		cmd = exec.Command(pyExe, "-B", "-c", script)
	} else {
		cmd = exec.Command("uv", "run", "--frozen", "--directory", cliDir, "python", "-B", "-c", script)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python parity helper failed: %v\nstderr:\n%s", err, stderr.String())
	}
	return stdout.Bytes()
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

func assertParity(t *testing.T, label string, goVal any, pyOut []byte) {
	t.Helper()
	goOut, err := canonicaljson.Marshal(goVal, canonicaljson.Options{TrailingNewline: true})
	if err != nil {
		t.Fatalf("%s: marshal go output: %v", label, err)
	}
	if bytes.Equal(goOut, pyOut) {
		return
	}
	var goPretty, pyPretty bytes.Buffer
	_ = json.Indent(&goPretty, goOut, "", "  ")
	_ = json.Indent(&pyPretty, pyOut, "", "  ")
	goLines := strings.Split(goPretty.String(), "\n")
	pyLines := strings.Split(pyPretty.String(), "\n")
	diffAt := -1
	for i := 0; i < len(goLines) && i < len(pyLines); i++ {
		if goLines[i] != pyLines[i] {
			diffAt = i
			break
		}
	}
	if diffAt < 0 {
		diffAt = min(len(goLines), len(pyLines))
	}
	start := max(0, diffAt-5)
	endGo := min(len(goLines), diffAt+10)
	endPy := min(len(pyLines), diffAt+10)
	t.Fatalf(
		"%s: canonical JSON mismatch at line %d (go %d bytes vs py %d bytes)\n--- GO [%d:%d] ---\n%s\n--- PY [%d:%d] ---\n%s",
		label, diffAt+1, len(goOut), len(pyOut),
		start, endGo, strings.Join(goLines[start:endGo], "\n"),
		start, endPy, strings.Join(pyLines[start:endPy], "\n"),
	)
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
