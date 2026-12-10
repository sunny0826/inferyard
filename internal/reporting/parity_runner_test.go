package reporting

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

func runPython(t *testing.T, script string, stdin []byte, args ...string) []byte {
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
		cmdArgs := append([]string{"-B", "-c", script}, args...)
		cmd = exec.Command(pyExe, cmdArgs...)
	} else {
		cmdArgs := append([]string{"run", "--frozen", "--directory", cliDir, "python", "-B", "-c", script}, args...)
		cmd = exec.Command("uv", cmdArgs...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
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
	endGo := min(len(goLines), diffAt+10)
	endPy := min(len(pyLines), diffAt+10)
	t.Fatalf(
		"%s: canonical JSON mismatch at line %d (go %d bytes vs py %d bytes)\n--- GO [%d:%d] ---\n%s\n--- PY [%d:%d] ---\n%s",
		label, diffAt+1, len(goBytes), len(pyBytes),
		start, endGo, strings.Join(goLines[start:endGo], "\n"),
		start, endPy, strings.Join(pyLines[start:endPy], "\n"),
	)
}

func assertBytesParity(t *testing.T, label string, got, want []byte) {
	t.Helper()
	if bytes.Equal(got, want) {
		return
	}
	t.Fatalf("%s: byte mismatch (go %d bytes vs py %d bytes)\n--- GO ---\n%s\n--- PY ---\n%s",
		label, len(got), len(want), string(got), string(want))
}
