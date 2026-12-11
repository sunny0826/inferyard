package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/matrix"
)

func TestW4cMCPRealBinaryStdioLifecycle(t *testing.T) {
	bin := buildW4cCLI(t)
	tmp := t.TempDir()

	cmd := exec.Command(bin, "mcp")
	cmd.Env = append(os.Environ(), "INFERYARD_NO_DAEMON=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start mcp: %v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	reader := bufio.NewReader(stdout)
	rpc := func(id int, method string, params map[string]any) map[string]any {
		t.Helper()
		msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
		if params != nil {
			msg["params"] = params
		}
		raw, _ := json.Marshal(msg)
		if _, err := stdin.Write(append(raw, '\n')); err != nil {
			t.Fatalf("write rpc %s: %v", method, err)
		}
		lineCh := make(chan string, 1)
		errCh := make(chan error, 1)
		go func() {
			line, rErr := reader.ReadString('\n')
			if rErr != nil {
				errCh <- rErr
				return
			}
			lineCh <- line
		}()
		select {
		case line := <-lineCh:
			var resp map[string]any
			if err := json.Unmarshal([]byte(line), &resp); err != nil {
				t.Fatalf("parse rpc %s reply %q: %v", method, line, err)
			}
			return resp
		case rErr := <-errCh:
			t.Fatalf("read rpc %s failed: %v (stderr=%s)", method, rErr, stderrBuf.String())
		case <-time.After(15 * time.Second):
			t.Fatalf("rpc %s timed out (stderr=%s)", method, stderrBuf.String())
		}
		return nil
	}

	initResp := rpc(1, "initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}})
	initRes := initResp["result"].(map[string]any)
	if initRes["protocolVersion"] != "2024-11-05" || initRes["serverInfo"].(map[string]any)["name"] != "inferyard" {
		t.Fatalf("unexpected initialize: %+v", initRes)
	}

	listResp := rpc(2, "tools/list", nil)
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 4 {
		t.Fatalf("expected exactly 4 tools, got %d", len(tools))
	}

	schResp := rpc(3, "tools/call", map[string]any{"name": "schema", "arguments": map[string]any{"name": "matrix_summary"}})
	schRes := schResp["result"].(map[string]any)
	if schRes["isError"] == true {
		t.Fatalf("schema error: %+v", schRes)
	}

	badPlan := w4cSamplePlan("0.0.0-mismatch")
	valBad := rpc(4, "tools/call", map[string]any{"name": "matrix_validate", "arguments": map[string]any{"plan": badPlan}})
	valBadSC := valBad["result"].(map[string]any)["structuredContent"].(map[string]any)
	if valBadSC["valid"] != false {
		t.Fatalf("expected invalid version_mismatch, got %+v", valBadSC)
	}

	plan := w4cSamplePlan(version)
	planPath := filepath.Join(tmp, "mcp-plan.json")
	planRaw, _ := json.Marshal(plan)
	_ = os.WriteFile(planPath, planRaw, 0o644)
	outDir := filepath.Join(tmp, "mcp-out")
	seedTerminalResumeDir(t, outDir, plan)

	lk, err := matrix.AcquireOutputLock(outDir, 0)
	if err != nil {
		t.Fatalf("AcquireOutputLock: %v", err)
	}
	dup := rpc(5, "tools/call", map[string]any{"name": "matrix_start", "arguments": map[string]any{"plan_path": planPath, "out": outDir}})
	dupRes := dup["result"].(map[string]any)
	if dupRes["isError"] != true || !strings.Contains(dupRes["content"].([]any)[0].(map[string]any)["text"].(string), "matrix_already_running") {
		_ = lk.Release()
		t.Fatalf("expected matrix_already_running, got %+v", dupRes)
	}
	_ = lk.Release()

	started := rpc(6, "tools/call", map[string]any{"name": "matrix_start", "arguments": map[string]any{"plan_path": planPath, "out": outDir}})
	startRes := started["result"].(map[string]any)
	if startRes["isError"] == true {
		t.Fatalf("matrix_start failed: %+v", startRes)
	}

	deadline := time.Now().Add(15 * time.Second)
	var statusSC map[string]any
	for time.Now().Before(deadline) {
		st := rpc(7, "tools/call", map[string]any{"name": "matrix_status", "arguments": map[string]any{"out": outDir}})
		statusSC = st["result"].(map[string]any)["structuredContent"].(map[string]any)
		if statusSC["running"] == false && statusSC["summary"] != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if statusSC["running"] != false || statusSC["summary"] == nil {
		t.Fatalf("expected completed matrix_status with summary, got %+v", statusSC)
	}
	if statusSC["summary"].(map[string]any)["status"] != "partial" {
		t.Fatalf("expected partial summary status, got %+v", statusSC["summary"])
	}
}

func TestW4cGoPythonMCPParity(t *testing.T) {
	cliDir := filepath.Join(repoRoot(t), "cli")
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skip("uv not available for Go/Python parity check")
	}
	goBin := buildW4cCLI(t)

	plan := w4cSamplePlan(version)
	reqs := []any{
		map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-03-26"}},
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "schema", "arguments": map[string]any{"name": "matrix_plan"}}},
		map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "schema", "arguments": map[string]any{"name": "matrix_summary"}}},
		map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "matrix_validate", "arguments": map[string]any{"plan": plan}}},
		map[string]any{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "matrix_validate", "arguments": map[string]any{"plan": w4cSamplePlan("0.0.0")}}},
	}
	var payload bytes.Buffer
	for _, r := range reqs {
		b, _ := json.Marshal(r)
		payload.Write(b)
		payload.WriteByte('\n')
	}

	runMCP := func(cmd *exec.Cmd) []any {
		t.Helper()
		cmd.Stdin = bytes.NewReader(payload.Bytes())
		cmd.Env = append(os.Environ(), "INFERYARD_NO_DAEMON=1")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("mcp %v failed: %v", cmd.Args, err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		res := make([]any, 0, len(lines))
		for _, l := range lines {
			val, pErr := canonicaljson.ParseStrict([]byte(l))
			if pErr != nil {
				t.Fatalf("parse line %q: %v", l, pErr)
			}
			res = append(res, val)
		}
		return res
	}

	c := exec.Command(uvPath, "run", "--frozen", "python", "-c", "import inferyard")
	c.Dir = cliDir
	if out, err2 := c.CombinedOutput(); err2 != nil {
		t.Skipf("python cli venv unavailable: %v (%s)", err2, out)
	}

	pyCmd := exec.Command(uvPath, "run", "--frozen", "python", "-m", "inferyard", "mcp")
	pyCmd.Dir = cliDir
	goReplies := runMCP(exec.Command(goBin, "mcp"))
	pyReplies := runMCP(pyCmd)
	if len(goReplies) != len(pyReplies) {
		t.Fatalf("reply count mismatch: go=%d py=%d", len(goReplies), len(pyReplies))
	}
	for i := range goReplies {
		goObj := goReplies[i].(map[string]any)["result"].(map[string]any)
		pyObj := pyReplies[i].(map[string]any)["result"].(map[string]any)
		if scGo, hasSC := goObj["structuredContent"]; hasSC {
			scPy := pyObj["structuredContent"]
			bGo, _ := canonicaljson.Marshal(scGo, canonicaljson.Options{})
			bPy, _ := canonicaljson.Marshal(scPy, canonicaljson.Options{})
			if !bytes.Equal(bGo, bPy) {
				t.Fatalf("reply %d structuredContent mismatch:\nGO: %s\nPY: %s", i+1, bGo, bPy)
			}
			continue
		}
		bGo, _ := canonicaljson.Marshal(goObj, canonicaljson.Options{})
		bPy, _ := canonicaljson.Marshal(pyObj, canonicaljson.Options{})
		if !bytes.Equal(bGo, bPy) {
			t.Fatalf("reply %d result mismatch:\nGO: %s\nPY: %s", i+1, bGo, bPy)
		}
	}
}
