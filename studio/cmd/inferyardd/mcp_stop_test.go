package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/localnode"
)

func waitMCPProcessGone(t *testing.T, pid, startTicks int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: pid, StartTicks: startTicks})
		if err != nil || !same {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("expected process pid=%d ticks=%d to exit", pid, startTicks)
}

func TestInferyarddMCPHeadlessStopsDaemonOwnedServices(t *testing.T) {
	stateDir := shortMCPTempDir(t)
	sockPath := filepath.Join(stateDir, localnode.DefaultSocketName)
	configDir := t.TempDir()
	workspaceDir := filepath.Join(configDir, "workspace")
	seedHeadlessWorkspaceAndReport(t, configDir, workspaceDir)

	binPath := buildTestInferyarddBinary(t)
	startTestNodeServe(t, binPath, stateDir, sockPath, t.TempDir())

	svc1 := startTestStandaloneService(t, binPath, sockPath, "svc-mcp-stop-one")
	svc2 := startTestStandaloneService(t, binPath, sockPath, "svc-mcp-stop-all")
	assertMCPProcessAlive(t, svc1.PID, svc1.StartTicks)
	assertMCPProcessAlive(t, svc2.PID, svc2.StartTicks)

	cmd := exec.Command(binPath, "mcp",
		"--state-dir", stateDir, "--socket", sockPath,
		"--config-dir", configDir, "--client-id", "mcp-stop-e2e",
	)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var mcpStderr bytes.Buffer
	cmd.Stderr = &mcpStderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start inferyardd mcp: %v", err)
	}
	t.Cleanup(func() {
		_ = stdinPipe.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	reader := bufio.NewReader(stdoutPipe)
	sendRPC := func(line string) {
		t.Helper()
		if _, err := io.WriteString(stdinPipe, line+"\n"); err != nil {
			t.Fatalf("write rpc: %v", err)
		}
	}
	readRPC := func() map[string]any {
		t.Helper()
		type res struct {
			line string
			err  error
		}
		ch := make(chan res, 1)
		go func() {
			line, rErr := reader.ReadString('\n')
			ch <- res{line, rErr}
		}()
		select {
		case out := <-ch:
			if out.err != nil {
				t.Fatalf("read rpc: %v (stderr=%s)", out.err, mcpStderr.String())
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(out.line), &doc); err != nil {
				t.Fatalf("decode rpc %q: %v", out.line, err)
			}
			return doc
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for MCP response (stderr=%s)", mcpStderr.String())
			return nil
		}
	}

	// Initialize handshake.
	sendRPC(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"stop-e2e","version":"1.0"}}}`)
	_ = readRPC()
	sendRPC(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	// 1. Single service_stop(wait=true) actually terminates svc1 owned by daemon, leaving svc2 running.
	sendRPC(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"service_stop","arguments":{"service_id":%q,"wait":true}}}`, svc1.ServiceID))
	stopOne := mustStructuredToolResult(t, readRPC())
	if stopOne["stopped"] != true {
		t.Fatalf("unexpected service_stop payload: %+v", stopOne)
	}
	waitMCPProcessGone(t, svc1.PID, svc1.StartTicks)
	assertMCPProcessAlive(t, svc2.PID, svc2.StartTicks)

	sendRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"services_list"}}`)
	listAfterOne := mustStructuredToolResult(t, readRPC())
	svcsAfterOne, _ := listAfterOne["services"].([]any)
	if len(svcsAfterOne) != 1 || svcsAfterOne[0].(map[string]any)["service_id"] != svc2.ServiceID {
		t.Fatalf("expected only svc2 active after stopping svc1, got %+v", listAfterOne)
	}

	// 2. services_stop_all(confirm=true) actually terminates remaining daemon-owned svc2.
	sendRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"services_stop_all","arguments":{"confirm":true}}}`)
	stopAll := mustStructuredToolResult(t, readRPC())
	if stopAll["stopped"] != true {
		t.Fatalf("unexpected services_stop_all payload: %+v", stopAll)
	}
	waitMCPProcessGone(t, svc2.PID, svc2.StartTicks)

	sendRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"services_list"}}`)
	listAfterAll := mustStructuredToolResult(t, readRPC())
	if svcsAfterAll, _ := listAfterAll["services"].([]any); len(svcsAfterAll) != 0 {
		t.Fatalf("expected 0 active services after services_stop_all, got %+v", listAfterAll)
	}

	_ = stdinPipe.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("inferyardd mcp exited with error: %v (stderr=%s)", err, mcpStderr.String())
	}

	// 3. Daemon SQLite state confirms both services recorded as stopped.
	listOut, err := exec.Command(binPath, "service", "list", "--socket", sockPath).CombinedOutput()
	if err != nil {
		t.Fatalf("service list after stops: %v\n%s", err, string(listOut))
	}
	var finalList localnode.ListServicesResult
	if err := json.Unmarshal(listOut, &finalList); err != nil {
		t.Fatalf("decode service list: %v (%s)", err, string(listOut))
	}
	states := map[string]string{}
	for _, rec := range finalList.Services {
		states[rec.ServiceID] = rec.State
	}
	if states[svc1.ServiceID] != localnode.ServiceStateStopped || states[svc2.ServiceID] != localnode.ServiceStateStopped {
		t.Fatalf("expected both services stopped in daemon DB, got %+v", states)
	}
}
