package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/hostlock"
	"inferyard/internal/matrix"
	"inferyard/internal/platforms"
)

func TestW4cReviewMatrixHostLockDirBlockedBeforeTrial(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)

	lockDir := filepath.Join(tmp, "isolated-lock")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(lockDir, hostlock.LockFileName)
	statePath := filepath.Join(lockDir, hostlock.StateFileName)
	pid := os.Getpid()
	ticks, err := platforms.ProcessStartTicks(pid)
	if err != nil {
		t.Fatalf("ProcessStartTicks(self): %v", err)
	}
	lk, err := hostlock.Acquire(lockPath, statePath)
	if err != nil {
		t.Fatalf("hostlock.Acquire: %v", err)
	}
	if _, err := lk.MarkDirty("prior-live-run", "http://127.0.0.1:48123", int64(pid), ticks, "req-1", "run"); err != nil {
		_ = lk.Release()
		t.Fatalf("MarkDirty: %v", err)
	}
	if err := lk.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// Plan points to non-existent engine/model paths; if preflight misses the dirty host lock,
	// matrix run would enter the trial and fail with invalid_input (exit 3) instead of blocked (exit 2).
	planDoc := map[string]any{
		"schema_version":   3,
		"run_id":           "w4c-dirty-lock-check",
		"node":             "review-node",
		"expected_version": matrix.DefaultVersion,
		"suite":            "zh-core",
		"reasoning_mode":   "off",
		"groups": []any{map[string]any{
			"id":            "g1",
			"engines":       []any{map[string]any{"name": "Missing", "path": filepath.Join(tmp, "missing-llama"), "family": "llama-cpp"}},
			"models":        []any{map[string]any{"name": "M", "path": filepath.Join(tmp, "missing.gguf")}},
			"context_sizes": []any{4096},
		}},
	}
	planBytes, _ := json.Marshal(planDoc)
	planPath := filepath.Join(tmp, "dirty-plan.json")
	if err := os.WriteFile(planPath, planBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "matrix-out")
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": lockDir,
	})
	code, out, stderr := runCLI(t, root, env, goBin, "matrix", "run", "--plan", planPath, "--out", outDir)
	if code != 2 {
		t.Fatalf("expected exit 2 (host_lock_dirty) before trial, got code=%d stderr=%s stdout=%s", code, stderr, out)
	}
	var envResp struct {
		Status      string         `json:"status"`
		Limitations []string       `json:"limitations"`
		Details     map[string]any `json:"details"`
	}
	if err := json.Unmarshal(out, &envResp); err != nil {
		t.Fatalf("invalid JSON response: %v\n%s", err, out)
	}
	if envResp.Status != "blocked" || len(envResp.Limitations) != 1 || envResp.Limitations[0] != "host_lock_dirty" {
		t.Fatalf("expected status=blocked limitations=[host_lock_dirty], got %s", out)
	}
	sumPath, _ := envResp.Details["summary"].(string)
	sumRaw, err := os.ReadFile(sumPath)
	if err != nil {
		t.Fatalf("read matrix-summary.json: %v", err)
	}
	var sumDoc map[string]any
	if err := json.Unmarshal(sumRaw, &sumDoc); err != nil || sumDoc["blocked_reason"] != "host_lock_dirty" {
		t.Fatalf("expected blocked_reason=host_lock_dirty in matrix-summary.json, got %s", sumRaw)
	}
}

func TestW4cReviewMatrixFloatContextSizeRejectedInCLIAndMCP(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	// Raw JSON deliberately uses float spelling `4096.0` in context_sizes.
	rawFloatPlan := `{"schema_version":3,"run_id":"float-ctx","node":"review","expected_version":"` + matrix.DefaultVersion + `","suite":"zh-core","reasoning_mode":"off","groups":[{"id":"g1","engines":[{"name":"E","path":"/tmp/e","family":"llama-cpp"}],"models":[{"name":"M","path":"/tmp/m.gguf"}],"context_sizes":[4096.0]}]}`
	planPath := filepath.Join(tmp, "float-ctx-plan.json")
	if err := os.WriteFile(planPath, []byte(rawFloatPlan), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Go CLI `matrix run` must reject float context_sizes with exit 2.
	code, out, _ := runCLI(t, root, env, goBin, "matrix", "run", "--plan", planPath, "--out", filepath.Join(tmp, "out"))
	if code != 2 {
		t.Fatalf("CLI matrix run expected exit 2 for float context_sizes, got %d: %s", code, out)
	}

	// 2. Go MCP `matrix_validate` (both inline plan and plan_path) must return valid=false naming context_sizes[0].
	mcpInput := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"matrix_validate","arguments":{"plan":` + rawFloatPlan + `}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"matrix_validate","arguments":{"plan_path":` + mustJSONString(t, planPath) + `}}}`,
	}, "\n") + "\n"

	runMCP := func(cmd *exec.Cmd) []map[string]any {
		cmd.Dir = root
		cmd.Env = env
		cmd.Stdin = strings.NewReader(mcpInput)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("mcp run failed: %v stderr=%s", err, stderr.String())
		}
		var resps []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var row map[string]any
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatalf("invalid MCP response line %q: %v", line, err)
			}
			resps = append(resps, row)
		}
		return resps
	}

	assertMCPFloatError := func(label string, resp map[string]any) {
		t.Helper()
		result, _ := resp["result"].(map[string]any)
		if result["isError"] != true {
			t.Fatalf("%s expected isError=true for float context_sizes, got %+v", label, result)
		}
		content, _ := result["content"].([]any)
		var text string
		if len(content) > 0 {
			if c0, ok := content[0].(map[string]any); ok {
				text, _ = c0["text"].(string)
			}
		}
		if !strings.Contains(text, "context_sizes[0]") {
			t.Fatalf("%s expected error mentioning context_sizes[0], got %q", label, text)
		}
	}

	goResps := runMCP(exec.Command(goBin, "mcp"))
	if len(goResps) != 3 {
		t.Fatalf("expected 3 Go MCP responses, got %d", len(goResps))
	}
	assertMCPFloatError("Go MCP inline", goResps[1])
	assertMCPFloatError("Go MCP plan_path", goResps[2])

	// 3. Cross-check against Python MCP `matrix_validate` (inline plan and plan_path).
	pyCmd := w4cPythonMCPCmd(t, root)
	pyResps := runMCP(pyCmd)
	if len(pyResps) != 3 {
		t.Fatalf("expected 3 Python MCP responses, got %d", len(pyResps))
	}
	assertMCPFloatError("Python MCP inline", pyResps[1])
	assertMCPFloatError("Python MCP plan_path", pyResps[2])
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func w4cPythonMCPCmd(t *testing.T, root string) *exec.Cmd {
	t.Helper()
	venvPy := filepath.Join(root, "cli", ".venv", "bin", "python")
	if _, err := os.Stat(venvPy); err == nil {
		return exec.Command(venvPy, "-m", "inferyard", "mcp")
	}
	return exec.Command("uv", "run", "--frozen", "--project", filepath.Join(root, "cli"), "inferyard", "mcp")
}
