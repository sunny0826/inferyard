package progress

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

func runPython(t *testing.T, script string, args ...string) ([]byte, []byte, error) {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyBin string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyBin = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyBin != "" {
		cmd = exec.Command(pyBin, append([]string{"-B", "-c", script}, args...)...)
	} else {
		cmd = exec.Command("uv", append([]string{"run", "--project", cliDir, "--frozen", "python", "-B", "-c", script}, args...)...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"), "INFERYARD_NO_DAEMON=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func mustRunPython(t *testing.T, script string, args ...string) []byte {
	t.Helper()
	out, stderr, err := runPython(t, script, args...)
	if err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, string(out), string(stderr))
	}
	return out
}

const pyProgressScript = `
import io, json, sys
from contextlib import redirect_stdout
from inferyard.cli import main
from inferyard.contracts.validation import json_bytes

argv = ["progress", "--workspace", sys.argv[1]]
if sys.argv[2]:
    argv += ["--results", sys.argv[2]]
if sys.argv[3]:
    argv += ["--reports", sys.argv[3]]
buf = io.StringIO()
with redirect_stdout(buf):
    code = main(argv)
if code != 0:
    sys.stderr.write(buf.getvalue())
    sys.exit(code)
doc = json.loads(buf.getvalue())
sys.stdout.buffer.write(json_bytes(doc))
`

func pyProgressCanonical(t *testing.T, opts InspectOptions) []byte {
	t.Helper()
	return mustRunPython(t, pyProgressScript, opts.Workspace, opts.Results, opts.Reports)
}

func assertProgressParity(t *testing.T, label string, opts InspectOptions) map[string]any {
	t.Helper()
	pyBytes := pyProgressCanonical(t, opts)
	goDoc, err := InspectWorkspace(t.Context(), opts)
	if err != nil {
		t.Fatalf("%s: InspectWorkspace failed: %v", label, err)
	}
	assertJSONParity(t, label, goDoc, pyBytes)
	return goDoc
}

func assertProgressBlockedParity(t *testing.T, label string, opts InspectOptions) {
	t.Helper()
	_, _, pyErr := runPython(t, pyProgressScript, opts.Workspace, opts.Results, opts.Reports)
	if pyErr == nil {
		t.Fatalf("%s: expected Python progress to fail, but succeeded", label)
	}
	_, goErr := InspectWorkspace(t.Context(), opts)
	if goErr == nil {
		t.Fatalf("%s: expected Go InspectWorkspace to fail, but succeeded", label)
	}
}

func assertJSONParity(t *testing.T, label string, goVal any, pyBytes []byte) {
	t.Helper()
	goBytes, err := canonicaljson.MarshalCompact(goVal)
	if err != nil {
		t.Fatalf("%s: marshal go value: %v", label, err)
	}
	if bytes.Equal(goBytes, pyBytes) {
		return
	}
	var goPretty, pyPretty bytes.Buffer
	_ = json.Indent(&goPretty, goBytes, "", "  ")
	_ = json.Indent(&pyPretty, pyBytes, "", "  ")
	goLines := strings.Split(goPretty.String(), "\n")
	pyLines := strings.Split(pyPretty.String(), "\n")
	diffAt := min(len(goLines), len(pyLines))
	for i := 0; i < len(goLines) && i < len(pyLines); i++ {
		if goLines[i] != pyLines[i] {
			diffAt = i
			break
		}
	}
	start := max(0, diffAt-5)
	endGo := min(len(goLines), diffAt+12)
	endPy := min(len(pyLines), diffAt+12)
	t.Fatalf(
		"%s: canonical JSON mismatch at line %d (go %d vs py %d bytes)\n--- GO [%d:%d] ---\n%s\n--- PY [%d:%d] ---\n%s",
		label, diffAt+1, len(goBytes), len(pyBytes),
		start, endGo, strings.Join(goLines[start:endGo], "\n"),
		start, endPy, strings.Join(pyLines[start:endPy], "\n"),
	)
}

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	raw, err := canonicaljson.MarshalCompact(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeTextFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

const pyInitWorkspaceScript = `
import io, sys
from contextlib import redirect_stdout
from inferyard.cli import main

ws = sys.argv[1]
bundles = sys.argv[2:]
argv = ["init", "--out", ws]
for b in bundles:
    argv += ["--bundle", b]
buf = io.StringIO()
with redirect_stdout(buf):
    code = main(argv)
if code != 0:
    sys.stderr.write(buf.getvalue())
    sys.exit(code)
`
