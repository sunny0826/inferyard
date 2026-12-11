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

func TestW4cMCPProtocolAndSchemaContracts(t *testing.T) {
	root := repoRoot(t)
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

	cmd := exec.Command(goBin, "mcp")
	cmd.Stdin = bytes.NewReader(payload.Bytes())
	cmd.Env = append(os.Environ(), "INFERYARD_NO_DAEMON=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mcp failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("reply count=%d want %d\nraw=%s", len(lines), len(reqs), out)
	}
	replies := make([]map[string]any, len(lines))
	for i, l := range lines {
		val, pErr := canonicaljson.ParseStrict([]byte(l))
		if pErr != nil {
			t.Fatalf("parse line %d (%q): %v", i+1, l, pErr)
		}
		replies[i] = val.(map[string]any)["result"].(map[string]any)
	}

	if replies[0]["protocolVersion"] != "2025-03-26" {
		t.Errorf("initialize protocolVersion=%v want 2025-03-26", replies[0]["protocolVersion"])
	}
	tools := replies[1]["tools"].([]any)
	if len(tools) != 4 {
		t.Fatalf("tools/list count=%d want 4", len(tools))
	}
	for idx, sName := range []string{"matrix_plan", "matrix_summary"} {
		diskRaw, err := os.ReadFile(filepath.Join(root, "schemas", sName+".schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		sc := replies[2+idx]["structuredContent"]
		gotRaw, _ := canonicaljson.MarshalCompact(sc)
		if string(gotRaw) != canonicalizeJSON(t, sName, diskRaw) {
			t.Errorf("MCP schema(%s) differs from schemas/%s.schema.json", sName, sName)
		}
	}
	validSC := replies[4]["structuredContent"].(map[string]any)
	if validSC["valid"] != true {
		t.Errorf("expected valid=true for current version plan, got %+v", validSC)
	}
	mismatchSC := replies[5]["structuredContent"].(map[string]any)
	if mismatchSC["valid"] != false {
		t.Errorf("expected valid=false for mismatched version plan, got %+v", mismatchSC)
	}
}
