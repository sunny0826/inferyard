package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/localnode"
	"inferyard/studio/internal/remote"
)

func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER_PROCESS") != "1" {
		return
	}
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	select {
	case <-sigCh:
	case <-time.After(10 * time.Minute):
	}
	os.Exit(0)
}

func TestMCPFlagParsingAndRejectsTestOnlyFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	for _, badArgs := range [][]string{
		{"mcp", "--sleep-helper"},
		{"mcp", "--debug-ui"},
		{"mcp", "unexpected-positional"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(badArgs, &stdout, &stderr); code != 1 {
			t.Fatalf("run(%v) exit=%d, want 1 (stderr=%q)", badArgs, code, stderr.String())
		}
	}

	stderr.Reset()
	cfg, ok := parseMCPFlags([]string{
		"--state-dir", "/tmp/iyd-state",
		"--socket", "custom.sock",
		"--config-dir", "/tmp/iyd-config",
		"--client-id", "mcp-client-1",
	}, &stderr)
	if !ok {
		t.Fatalf("expected valid mcp flags to parse, stderr=%q", stderr.String())
	}
	if cfg.stateDir != "/tmp/iyd-state" || cfg.socketPath != "custom.sock" || cfg.configDir != "/tmp/iyd-config" || cfg.clientID != "mcp-client-1" {
		t.Fatalf("unexpected parsed mcp flags: %+v", cfg)
	}
	stateDir, sockPath, configDir, err := resolveMCPPaths(cfg)
	if err != nil {
		t.Fatalf("resolveMCPPaths: %v", err)
	}
	if stateDir != filepath.Clean("/tmp/iyd-state") || sockPath != filepath.Join("/tmp/iyd-state", "custom.sock") || configDir != filepath.Clean("/tmp/iyd-config") {
		t.Fatalf("unexpected resolved mcp paths: state=%q sock=%q cfg=%q", stateDir, sockPath, configDir)
	}
}

func TestInferyarddMCPHeadlessRealBinaryE2E(t *testing.T) {
	stateDir := shortMCPTempDir(t)
	sockPath := filepath.Join(stateDir, localnode.DefaultSocketName)
	configDir := t.TempDir()
	workspaceDir := filepath.Join(configDir, "workspace")
	seedHeadlessWorkspaceAndReport(t, configDir, workspaceDir)

	binPath := buildTestInferyarddBinary(t)
	startTestNodeServe(t, binPath, stateDir, sockPath, t.TempDir())

	// Start a real live keep_on_exit standalone service owned by the daemon before launching `inferyardd mcp`.
	svcRec := startTestStandaloneService(t, binPath, sockPath, "svc-standalone-live")
	assertMCPProcessAlive(t, svcRec.PID, svcRec.StartTicks)

	// Hold :48860 (if free) across `inferyardd mcp` startup to prove it never attempts to bind Studio's Hub port.
	hubAddr := fmt.Sprintf(":%d", remote.DefaultHubPort)
	if probeLn, err := net.Listen("tcp", hubAddr); err == nil {
		t.Cleanup(func() { _ = probeLn.Close() })
	}

	mcpCmd := exec.Command(
		binPath, "mcp",
		"--state-dir", stateDir,
		"--socket", sockPath,
		"--config-dir", configDir,
		"--client-id", "mcp-e2e-client",
	)
	stdinPipe, err := mcpCmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdoutPipe, err := mcpCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var mcpStderr bytes.Buffer
	mcpCmd.Stderr = &mcpStderr
	if err := mcpCmd.Start(); err != nil {
		t.Fatalf("start inferyardd mcp: %v", err)
	}
	var mcpWaitErr error
	mcpDone := make(chan struct{})
	go func() {
		defer close(mcpDone)
		mcpWaitErr = mcpCmd.Wait()
	}()
	t.Cleanup(func() {
		select {
		case <-mcpDone:
			return
		default:
		}
		_ = stdinPipe.Close()
		select {
		case <-mcpDone:
			return
		case <-time.After(3 * time.Second):
		}
		_ = mcpCmd.Process.Kill()
		<-mcpDone
	})

	reader := bufio.NewReader(stdoutPipe)
	sendRPC := func(line string) {
		t.Helper()
		if _, err := io.WriteString(stdinPipe, line+"\n"); err != nil {
			t.Fatalf("write stdin %q: %v (stderr=%s)", line, err, mcpStderr.String())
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
			l, e := reader.ReadString('\n')
			ch <- res{line: l, err: e}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("read stdout RPC: %v (stderr=%s)", r.err, mcpStderr.String())
			}
			dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(r.line)))
			dec.UseNumber()
			var parsed map[string]any
			if err := dec.Decode(&parsed); err != nil {
				t.Fatalf("decode stdout JSON-RPC %q: %v", r.line, err)
			}
			return parsed
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for MCP response (stderr=%s)", mcpStderr.String())
			return nil
		}
	}

	// 1. initialize + notification silence.
	sendRPC(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	initResp := readRPC()
	initResult := mustMapField(t, initResp, "result")
	serverInfo := mustMapField(t, initResult, "serverInfo")
	if serverInfo["name"] != "inferyard-studio" || serverInfo["version"] != effectiveVersion() {
		t.Fatalf("unexpected serverInfo: %+v", serverInfo)
	}
	sendRPC(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	// 2. While `inferyardd mcp` is live, verify it did not write Studio GUI's mcp-endpoint.json.
	if _, statErr := os.Stat(filepath.Join(configDir, "mcp-endpoint.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected headless inferyardd mcp not to create mcp-endpoint.json, statErr=%v", statErr)
	}

	// 3. tools/list.
	sendRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	listResp := readRPC()
	listRaw, _ := json.Marshal(listResp["result"])
	for _, wantTool := range []string{"studio_status", "reports_list", "services_list"} {
		if !strings.Contains(string(listRaw), `"`+wantTool+`"`) {
			t.Fatalf("tools/list missing %s: %s", wantTool, string(listRaw))
		}
	}

	// 4. tools/call services_list must see the live daemon-owned service without Studio running.
	sendRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"services_list"}}`)
	svcResp := readRPC()
	svcStructured := mustStructuredToolResult(t, svcResp)
	servicesList, ok := svcStructured["services"].([]any)
	if !ok {
		t.Fatalf("services_list missing services array: %+v", svcStructured)
	}
	foundService := false
	for _, rawItem := range servicesList {
		item, _ := rawItem.(map[string]any)
		if item["service_id"] == "svc-standalone-live" {
			foundService = true
			if mustMCPInt64(t, item["pid"]) != svcRec.PID || mustMCPInt64(t, item["start_ticks"]) != svcRec.StartTicks || item["state"] != localnode.ServiceStateRunning {
				t.Fatalf("daemon service mismatch in services_list: got=%+v want pid=%d ticks=%d", item, svcRec.PID, svcRec.StartTicks)
			}
		}
	}
	if !foundService {
		t.Fatalf("services_list did not include daemon-owned svc-standalone-live: %+v", svcStructured)
	}

	// 4b. tools/call service_get resolves the daemon-owned service by ID.
	sendRPC(`{"jsonrpc":"2.0","id":31,"method":"tools/call","params":{"name":"service_get","arguments":{"service_id":"svc-standalone-live"}}}`)
	getSvcResp := readRPC()
	getSvcStructured := mustStructuredToolResult(t, getSvcResp)
	if getSvcStructured["service_id"] != "svc-standalone-live" || mustMCPInt64(t, getSvcStructured["pid"]) != svcRec.PID {
		t.Fatalf("unexpected service_get payload: %+v", getSvcStructured)
	}

	// 5. tools/call studio_status works headless without Studio GUI.
	sendRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"studio_status"}}`)
	statusResp := readRPC()
	statusStructured := mustStructuredToolResult(t, statusResp)
	if statusStructured["status"] == nil || statusStructured["readiness"] == nil {
		t.Fatalf("unexpected studio_status payload: %+v", statusStructured)
	}

	// 6. tools/call reports_list reads settings.json + workspace reports directly from disk.
	sendRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"reports_list","arguments":{"local_only":true}}}`)
	reportsResp := readRPC()
	reportsStructured := mustStructuredToolResult(t, reportsResp)
	wantReportsRoot := filepath.Join(workspaceDir, "reports")
	if reportsStructured["reports_root"] != wantReportsRoot {
		t.Fatalf("reports_root = %v, want %q", reportsStructured["reports_root"], wantReportsRoot)
	}
	reportsArr, ok := reportsStructured["reports"].([]any)
	if !ok || len(reportsArr) != 1 {
		t.Fatalf("expected 1 on-disk report in reports_list, got %+v", reportsStructured)
	}
	firstRep, _ := reportsArr[0].(map[string]any)
	if firstRep["report_id"] != "report-headless-1" || firstRep["unreadable"] == true {
		t.Fatalf("unexpected report summary: %+v", firstRep)
	}

	// 7. Close stdin -> `inferyardd mcp` must exit cleanly with code 0.
	if err := stdinPipe.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	select {
	case <-mcpDone:
		if mcpWaitErr != nil {
			t.Fatalf("expected inferyardd mcp clean exit 0 on EOF, got %v (stderr=%s)", mcpWaitErr, mcpStderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for inferyardd mcp exit after stdin EOF (stderr=%s)", mcpStderr.String())
	}

	// 8. Standalone service PID & StartTicks MUST remain 100% untouched after `inferyardd mcp` exits.
	assertMCPProcessAlive(t, svcRec.PID, svcRec.StartTicks)
	listCmd := exec.Command(binPath, "service", "list", "--socket", sockPath)
	listOut, err := listCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("service list after mcp exit: %v\n%s", err, string(listOut))
	}
	var after localnode.ListServicesResult
	if err := json.Unmarshal(listOut, &after); err != nil {
		t.Fatalf("decode service list: %v (%s)", err, string(listOut))
	}
	stillRunning := false
	for _, rec := range after.Services {
		if rec.ServiceID == "svc-standalone-live" && rec.State == localnode.ServiceStateRunning && rec.PID == svcRec.PID && rec.StartTicks == svcRec.StartTicks {
			stillRunning = true
		}
	}
	if !stillRunning {
		t.Fatalf("expected svc-standalone-live still running with pid=%d ticks=%d after mcp exit, got %+v", svcRec.PID, svcRec.StartTicks, after.Services)
	}
}

func mustMCPInt64(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			t.Fatalf("parse json.Number %q: %v", n, err)
		}
		return i
	case float64:
		return int64(n)
	default:
		t.Fatalf("expected JSON integer, got %T (%v)", v, v)
		return 0
	}
}

func shortMCPTempDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "iyd-mcp-*")
	if err != nil {
		t.Fatalf("mkdir short temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func buildTestInferyarddBinary(t *testing.T) string {
	t.Helper()
	binName := "inferyardd"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build inferyardd: %v\n%s", err, string(out))
	}
	return binPath
}

func seedHeadlessWorkspaceAndReport(t *testing.T, configDir, workspaceDir string) {
	t.Helper()
	reportDir := filepath.Join(workspaceDir, "reports", "report-headless-1")
	if err := os.MkdirAll(reportDir, 0o700); err != nil {
		t.Fatalf("mkdir report dir: %v", err)
	}
	fixturePath := filepath.Join("..", "..", "internal", "inferyard", "testdata", "studio-report.json")
	fixtureRaw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read studio-report fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(reportDir, "studio.json"), fixtureRaw, 0o600); err != nil {
		t.Fatalf("write studio.json: %v", err)
	}
	settingsRaw, _ := json.Marshal(map[string]any{
		"workspace_root":        workspaceDir,
		"keep_services_on_quit": false,
	})
	if err := os.WriteFile(filepath.Join(configDir, "settings.json"), settingsRaw, 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}
}

func startTestNodeServe(t *testing.T, binPath, stateDir, sockPath, lockDir string) {
	t.Helper()
	serveCmd := exec.Command(binPath, "node", "serve", "--state-dir", stateDir, "--socket", sockPath, "--host-lock-dir", lockDir)
	stdoutPipe, err := serveCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("node serve stdout pipe: %v", err)
	}
	var serveStderr bytes.Buffer
	serveCmd.Stderr = &serveStderr
	if err := serveCmd.Start(); err != nil {
		t.Fatalf("start node serve: %v", err)
	}
	t.Cleanup(func() {
		if serveCmd.Process != nil {
			_ = serveCmd.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- serveCmd.Wait() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = serveCmd.Process.Kill()
				<-done
			}
		}
	})
	readyCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		if sc.Scan() {
			readyCh <- sc.Text()
		}
	}()
	select {
	case line := <-readyCh:
		var ready readyNotice
		if err := json.Unmarshal([]byte(line), &ready); err != nil || !ready.Ready {
			t.Fatalf("invalid ready notice %q: err=%v stderr=%s", line, err, serveStderr.String())
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for node serve ready: stderr=%s", serveStderr.String())
	}
}

func startTestStandaloneService(t *testing.T, binPath, sockPath, serviceID string) localnode.ServiceRecord {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(
		binPath, "service", "start",
		"--socket", sockPath,
		"--id", serviceID,
		"--cmd", exe,
		"--retention", localnode.RetentionKeepOnExit,
		"--env", "GO_WANT_MCP_HELPER_PROCESS=1",
		"--", "-test.run=^TestMCPHelperProcess$",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("service start %s: %v\n%s", serviceID, err, string(out))
	}
	var rec localnode.ServiceRecord
	if err := json.Unmarshal(out, &rec); err != nil || rec.PID <= 0 || rec.StartTicks <= 0 {
		t.Fatalf("unexpected service start record: %s (err=%v)", string(out), err)
	}
	t.Cleanup(func() {
		_ = exec.Command(binPath, "service", "stop", "--socket", sockPath, "--id", serviceID).Run()
		if cur, err := proctree.StartTicks(rec.PID); err == nil && cur == rec.StartTicks {
			_ = proctree.SignalPID(rec.PID, os.Kill)
		}
	})
	return rec
}

func assertMCPProcessAlive(t *testing.T, pid, ticks int64) {
	t.Helper()
	cur, err := proctree.StartTicks(pid)
	if err != nil || cur != ticks {
		t.Fatalf("expected process pid=%d ticks=%d alive, got ticks=%d err=%v (notExist=%v)", pid, ticks, cur, err, errors.Is(err, os.ErrNotExist))
	}
}

func mustMapField(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("expected object field %q in %+v", key, m)
	}
	return v
}

func mustStructuredToolResult(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if resp["error"] != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", resp["error"])
	}
	res := mustMapField(t, resp, "result")
	if res["isError"] == true {
		t.Fatalf("unexpected tool error result: %+v", res)
	}
	return mustMapField(t, res, "structuredContent")
}
