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
