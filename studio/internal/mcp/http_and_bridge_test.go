package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func newTestCoreService(t *testing.T) *core.Service {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	dir := t.TempDir()
	svc, err := core.New(ctx, core.Options{
		SettingsPath:  filepath.Join(dir, "settings.json"),
		HostStatePath: filepath.Join(dir, "host.json"),
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if len(args) > 0 && args[0] == "--version" {
				return inferyard.Execution{ExitCode: 0, Stdout: []byte("inferyard 1.0 source=release\n")}, nil
			}
			return inferyard.Execution{ExitCode: 0, Stdout: []byte(`{"status":"ok"}`)}, nil
		},
	})
	if err != nil {
		cancel()
		t.Fatalf("core.New failed: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		shutCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = svc.Shutdown(shutCtx)
	})
	return svc
}

func TestLocalServerSecurityAndEndpointOwnership(t *testing.T) {
	svc := newTestCoreService(t)
	endpointPath := filepath.Join(t.TempDir(), "mcp-endpoint.json")

	srv, err := StartLocalServer(svc, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer: %v", err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	// Discovery file permissions and content.
	info, err := os.Stat(endpointPath)
	if err != nil {
		t.Fatalf("stat endpoint file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}
	rec, err := ReadEndpointRecord(endpointPath)
	if err != nil {
		t.Fatalf("ReadEndpointRecord: %v", err)
	}
	if !strings.HasPrefix(rec.URL, "http://127.0.0.1:") || len(rec.Token) != 64 {
		t.Fatalf("unexpected endpoint record: %+v", rec)
	}

	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// 1. Missing bearer token -> 401.
	req, _ := http.NewRequest(http.MethodPost, rec.URL, strings.NewReader(body))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("post without auth: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", resp.StatusCode)
	}

	// 2. Wrong bearer token -> 401.
	req, _ = http.NewRequest(http.MethodPost, rec.URL, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("post wrong auth: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 wrong auth, got %d", resp.StatusCode)
	}

	// 3. Browser Origin header -> 403 even with valid token.
	req, _ = http.NewRequest(http.MethodPost, rec.URL, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+rec.Token)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("post with origin: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 with Origin header, got %d", resp.StatusCode)
	}

	// 4. DNS rebinding Host header -> 403.
	req, _ = http.NewRequest(http.MethodPost, rec.URL, strings.NewReader(body))
	req.Host = "evil.example:80"
	req.Header.Set("Authorization", "Bearer "+rec.Token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("post bad host: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for forged Host, got %d", resp.StatusCode)
	}

	// 5. GET -> 405, DELETE -> 204, notification POST -> 202.
	req, _ = http.NewRequest(http.MethodGet, rec.URL, nil)
	req.Header.Set("Authorization", "Bearer "+rec.Token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET /mcp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodDelete, rec.URL, nil)
	req.Header.Set("Authorization", "Bearer "+rec.Token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("DELETE /mcp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for DELETE, got %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, rec.URL, strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	req.Header.Set("Authorization", "Bearer "+rec.Token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("notification POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %d", resp.StatusCode)
	}

	// 6. Close removes endpoint only if still owned.
	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(endpointPath); !os.IsNotExist(err) {
		t.Fatalf("expected endpoint file removed after Close, got err=%v", err)
	}
}

func TestStdioBridgeOfflineConnectAndRestartReconnect(t *testing.T) {
	endpointPath := filepath.Join(t.TempDir(), "mcp-endpoint.json")
	bridge, err := NewStdioBridge(BridgeOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("NewStdioBridge: %v", err)
	}

	// Phase 1: Studio is NOT running -> initialize and tools/list still succeed; tools/call reports studio_not_running.
	initReply := bridge.Dispatch(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
	if !strings.Contains(string(initReply), ServerName) {
		t.Fatalf("offline initialize failed: %s", string(initReply))
	}
	offlineCall := bridge.Dispatch(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"studio_status"}}`))
	if !strings.Contains(string(offlineCall), "studio_not_running") {
		t.Fatalf("expected studio_not_running when Studio offline, got %s", string(offlineCall))
	}

	// Phase 2: Launch Studio instance #1 -> same bridge connects immediately.
	svc1 := newTestCoreService(t)
	srv1, err := StartLocalServer(svc1, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer #1: %v", err)
	}

	call1 := bridge.Dispatch(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"studio_status"}}`))
	var parsed1 map[string]any
	if err := json.Unmarshal(call1, &parsed1); err != nil {
		t.Fatalf("unmarshal call1: %v (%s)", err, string(call1))
	}
	res1 := parsed1["result"].(map[string]any)
	if res1["isError"] == true {
		t.Fatalf("expected live studio_status success, got %s", string(call1))
	}
	if res1["structuredContent"] == nil {
		t.Fatalf("expected structuredContent in studio_status result")
	}

	// Phase 3: Studio restarts on a brand new port & token -> same bridge reconnects automatically.
	if err := srv1.Close(context.Background()); err != nil {
		t.Fatalf("close srv1: %v", err)
	}
	svc2 := newTestCoreService(t)
	srv2, err := StartLocalServer(svc2, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer #2: %v", err)
	}
	defer func() { _ = srv2.Close(context.Background()) }()

	// Exercise Serve loop over stdin/stdout too.
	stdin := bytes.NewBufferString("{\"jsonrpc\":\"2.0\",\"id\":4,\"method\":\"tools/call\",\"params\":{\"name\":\"studio_status\"}}\n")
	var stdout, stderr bytes.Buffer
	if err := bridge.Serve(context.Background(), stdin, &stdout, &stderr); err != nil {
		t.Fatalf("Serve after restart: %v", err)
	}
	if !strings.Contains(stdout.String(), `"structuredContent"`) || strings.Contains(stdout.String(), `"isError":true`) {
		t.Fatalf("expected seamless reconnect after restart, got stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
}

func TestEndpointRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "mcp-endpoint.json")
	if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteEndpointRecord(link, EndpointRecord{URL: "http://127.0.0.1:1/mcp", Token: "abc"}); err == nil {
		t.Fatal("expected WriteEndpointRecord to reject symlink")
	}
	if _, err := ReadEndpointRecord(link); err == nil {
		t.Fatal("expected ReadEndpointRecord to reject symlink")
	}
}

func TestProtocolVersionPersistenceAndBridgeEdgeCases(t *testing.T) {
	svc := newTestCoreService(t)
	endpointPath := filepath.Join(t.TempDir(), "mcp-endpoint.json")
	srv, err := StartLocalServer(svc, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer: %v", err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	// Unsupported MCP-Protocol-Version header is rejected with 400.
	rec := srv.Endpoint()
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	badVerReq, _ := http.NewRequest(http.MethodPost, rec.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	badVerReq.Header.Set("Authorization", "Bearer "+rec.Token)
	badVerReq.Header.Set("MCP-Protocol-Version", "1999-01-01")
	badResp, err := client.Do(badVerReq)
	if err != nil {
		t.Fatalf("bad version POST: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported protocol version, got %d", badResp.StatusCode)
	}

	// Negotiating 2025-03-26 persists across subsequent bridge calls.
	bridge, err := NewStdioBridge(BridgeOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("NewStdioBridge: %v", err)
	}
	_ = bridge.Dispatch(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	_ = bridge.Dispatch(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	bridge.mu.Lock()
	gotVer := bridge.protocolVer
	bridge.mu.Unlock()
	if gotVer != "2025-03-26" {
		t.Fatalf("expected bridge protocolVer to stay 2025-03-26, got %q", gotVer)
	}

	// Online 413 error is surfaced as JSON-RPC error, not studio_not_running.
	hugePayload := []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"studio_status","arguments":{"pad":"` + strings.Repeat("a", maxRPCBodyBytes+1024) + `"}}}`)
	reply413 := bridge.Dispatch(context.Background(), hugePayload)
	if strings.Contains(string(reply413), "studio_not_running") || !strings.Contains(string(reply413), "413") {
		t.Fatalf("expected online 413 JSON-RPC error, got %s", string(reply413))
	}

	// Response exceeding bridge limit returns valid JSON-RPC error with matching ID instead of truncated JSON.
	bridge.maxRespBytes = 64
	oversized := bridge.Dispatch(context.Background(), []byte(`{"jsonrpc":"2.0","id":42,"method":"tools/list"}`))
	var oversizedResp rpcResponse
	if err := json.Unmarshal(oversized, &oversizedResp); err != nil {
		t.Fatalf("oversized response must be valid JSON, got %v (%s)", err, string(oversized))
	}
	if oversizedResp.Error == nil || string(oversizedResp.ID) != "42" {
		t.Fatalf("expected JSON-RPC error with id=42, got %s", string(oversized))
	}
}

func TestStdioBridgeConcurrentDispatchDoesNotDeadlock(t *testing.T) {
	svc := newTestCoreService(t)
	endpointPath := filepath.Join(t.TempDir(), "mcp-endpoint.json")
	srv, err := StartLocalServer(svc, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer: %v", err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	started := make(chan struct{})
	unblock := make(chan struct{})
	srv.handler.index["test_wait_confirm"] = Tool{
		Meta: ToolMeta{Name: "test_wait_confirm", Description: "blocks until confirmed", InputSchema: objSchema(nil)},
		Handler: func(ctx context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(started)
			select {
			case <-unblock:
				return map[string]any{"confirmed": true}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	srv.handler.index["test_send_confirm"] = Tool{
		Meta: ToolMeta{Name: "test_send_confirm", Description: "unblocks waiting tool", InputSchema: objSchema(nil)},
		Handler: func(_ context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(unblock)
			return map[string]any{"unblocked": true}, nil
		},
	}

	bridge, err := NewStdioBridge(BridgeOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("NewStdioBridge: %v", err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- bridge.Serve(context.Background(), pr, &stdout, &stderr)
	}()

	_, _ = pw.WriteString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"test_wait_confirm\"}}\n")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first request did not reach handler")
	}
	// Second request on the exact same stdio stream must proceed while first is still waiting.
	_, _ = pw.WriteString("{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"test_send_confirm\"}}\n")
	_ = pw.Close()

	select {
	case serveErr := <-done:
		if serveErr != nil {
			t.Fatalf("Serve failed: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StdioBridge deadlocked on concurrent request")
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON-RPC responses, got %d: %s", len(lines), stdout.String())
	}
	if !strings.Contains(stdout.String(), `"confirmed":true`) || !strings.Contains(stdout.String(), `"unblocked":true`) {
		t.Fatalf("missing expected concurrent results: %s", stdout.String())
	}
}

func TestStdioBridgeEOFCancelsBlockedInFlightRequest(t *testing.T) {
	svc := newTestCoreService(t)
	endpointPath := filepath.Join(t.TempDir(), "mcp-endpoint.json")
	srv, err := StartLocalServer(svc, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer: %v", err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	started := make(chan struct{})
	cancelled := make(chan struct{})
	srv.handler.index["test_block_until_cancel"] = Tool{
		Meta: ToolMeta{Name: "test_block_until_cancel", Description: "blocks until ctx cancelled", InputSchema: objSchema(nil)},
		Handler: func(ctx context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}

	bridge, err := NewStdioBridge(BridgeOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("NewStdioBridge: %v", err)
	}
	bridge.eofDrainTimeout = 80 * time.Millisecond

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- bridge.Serve(context.Background(), pr, &stdout, &stderr)
	}()

	_, _ = pw.WriteString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"test_block_until_cancel\"}}\n")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked tool never started")
	}
	// Close stdin before sending any confirmation -> bridge must cancel in-flight call and exit promptly.
	_ = pw.Close()

	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight HTTP request was not cancelled after stdin EOF")
	}
	select {
	case serveErr := <-done:
		if serveErr != nil {
			t.Fatalf("Serve returned error: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve hung after stdin EOF")
	}
}

func TestStdioBridgeContextCancelExitsWithOpenStdin(t *testing.T) {
	svc := newTestCoreService(t)
	endpointPath := filepath.Join(t.TempDir(), "mcp-endpoint.json")
	srv, err := StartLocalServer(svc, ServerOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("StartLocalServer: %v", err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	started := make(chan struct{})
	cancelled := make(chan struct{})
	srv.handler.index["test_block_for_sigterm"] = Tool{
		Meta: ToolMeta{Name: "test_block_for_sigterm", Description: "blocks until ctx cancelled", InputSchema: objSchema(nil)},
		Handler: func(ctx context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}

	bridge, err := NewStdioBridge(BridgeOptions{EndpointPath: endpointPath})
	if err != nil {
		t.Fatalf("NewStdioBridge: %v", err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- bridge.Serve(ctx, pr, &stdout, &stderr)
	}()

	_, _ = pw.WriteString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"test_block_for_sigterm\"}}\n")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked tool never started")
	}
	// Keep pw OPEN while cancelling ctx (simulating SIGTERM with open stdin).
	cancel()

	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight HTTP request was not cancelled on ctx cancel")
	}
	select {
	case serveErr := <-done:
		if serveErr != nil {
			t.Fatalf("Serve returned error: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve hung on open stdin after ctx cancel")
	}
}
