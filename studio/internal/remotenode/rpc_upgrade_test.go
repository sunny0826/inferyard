package remotenode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestNodeCLIUpgradeRejectsInvalidParams(t *testing.T) {
	invalidVersions := []any{
		nil, "", "   ", "abc", "1.2", "1.2.3-rc1", "1.2.3+meta", "../1.2.3", "v1.2.3/foo", 123,
	}
	for _, badVer := range invalidVersions {
		raw, _ := json.Marshal(map[string]any{"version": badVer})
		if _, _, rpcErr := parseUpgradeParams(raw); rpcErr == nil || rpcErr.Code != "invalid_params" {
			t.Fatalf("parseUpgradeParams(version=%#v) = %+v, want invalid_params", badVer, rpcErr)
		}
	}

	invalidProxies := []any{
		123,
		true,
		"ftp://proxy.test:8080",
		"socks5://proxy.test:1080",
		"http://user:pass@proxy.test:8080",
		"http://proxy.test:8080/path",
		"http://proxy.test:8080?x=1",
		"http://proxy.test:8080#frag",
		"http://proxy.test:8080\r\n",
		"http://proxy.test:",
		"http://proxy.test:70000",
	}
	for _, badProxy := range invalidProxies {
		raw, _ := json.Marshal(map[string]any{"version": "1.2.4", "proxy_origin": badProxy})
		if _, _, rpcErr := parseUpgradeParams(raw); rpcErr == nil || rpcErr.Code != "invalid_params" {
			t.Fatalf("parseUpgradeParams(proxy=%#v) = %+v, want invalid_params", badProxy, rpcErr)
		}
	}

	rawValid, _ := json.Marshal(map[string]any{
		"version":      "v1.2.4",
		"proxy_origin": "http://PROXY.TEST:7890/",
	})
	ver, proxy, rpcErr := parseUpgradeParams(rawValid)
	if rpcErr != nil || ver != "1.2.4" || proxy != "http://proxy.test:7890" {
		t.Fatalf("parseUpgradeParams(valid) = (%q, %q, %+v)", ver, proxy, rpcErr)
	}

	rawEmptyProxy, _ := json.Marshal(map[string]any{"version": "0.0.46", "proxy_origin": ""})
	ver, proxy, rpcErr = parseUpgradeParams(rawEmptyProxy)
	if rpcErr != nil || ver != "0.0.46" || proxy != "" {
		t.Fatalf("parseUpgradeParams(empty proxy) = (%q, %q, %+v)", ver, proxy, rpcErr)
	}
}

func TestNodeCLIUpgradeRejectsActiveJob(t *testing.T) {
	h := startPairedHubHarness(t)
	var fetchCalled atomic.Bool
	agent, err := NewAgent(AgentOptions{
		StateDir:      h.stateDir,
		CLIVersion:    "0.0.45",
		UpgradeSkipUV: true,
		UpgradeFetcher: func(_ context.Context, _, _ string) ([]byte, error) {
			fetchCalled.Store(true)
			return nil, errors.New("should not fetch")
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	jobDir := filepath.Join(h.stateDir, "jobs", "job-active-1")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicPrivateJSON(filepath.Join(jobDir, "job.json"), map[string]any{
		"job_id": "job-active-1",
		"state":  "running",
	}); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]any{"version": "0.0.46"})
	_, rpcErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
	if rpcErr == nil || rpcErr.Code != "run_active" {
		t.Fatalf("expected run_active, got %+v", rpcErr)
	}
	if fetchCalled.Load() {
		t.Fatal("fetcher must not be called when a job is active")
	}
}

func TestNodeCLIUpgradeRejectsConcurrentUpgrade(t *testing.T) {
	h := startPairedHubHarness(t)
	fetchStarted := make(chan struct{}, 1)
	releaseFetch := make(chan struct{})

	agent, err := NewAgent(AgentOptions{
		StateDir:      h.stateDir,
		CLIVersion:    "0.0.45",
		UpgradeSkipUV: true,
		UpgradeFetcher: func(_ context.Context, _, _ string) ([]byte, error) {
			select {
			case fetchStarted <- struct{}{}:
			default:
			}
			<-releaseFetch
			return nil, errors.New("simulated network failure")
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	raw, _ := json.Marshal(map[string]any{"version": "0.0.46"})
	firstErrCh := make(chan *remote.RPCError, 1)
	go func() {
		_, rpcErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
		firstErrCh <- rpcErr
	}()

	select {
	case <-fetchStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first upgrade fetch to start")
	}

	_, secondErr := agent.handleNodeCLIUpgrade(context.Background(), raw)
	if secondErr == nil || secondErr.Code != "upgrade_in_progress" {
		t.Fatalf("expected upgrade_in_progress on concurrent call, got %+v", secondErr)
	}

	close(releaseFetch)
	firstErr := <-firstErrCh
	if firstErr == nil || firstErr.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed from first upgrade, got %+v", firstErr)
	}
	if agent.upgrading.Load() {
		t.Fatal("upgrading guard must be cleared after failed upgrade")
	}
}

func TestNodeCLIUpgradeUntrustedHostAndRedirectRejection(t *testing.T) {
	badURLs := []string{
		"",
		"http://github.com/sunny0826/inferyard/releases/download/v1.2.4/SHA256SUMS",
		"https://user:pass@github.com/sunny0826/inferyard/releases/download/v1.2.4/SHA256SUMS",
		"https://evil.example.com/SHA256SUMS",
		"https://github.com.evil.com/SHA256SUMS",
		"https://github.com/a\r\nb",
	}
	for _, raw := range badURLs {
		if _, rpcErr := validateTrustedUpgradeURL(raw); rpcErr == nil || rpcErr.Code != "untrusted_download_host" {
			t.Fatalf("validateTrustedUpgradeURL(%q) = %+v, want untrusted_download_host", raw, rpcErr)
		}
	}
	for _, host := range []string{
		"github.com",
		"api.github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com",
	} {
		if _, rpcErr := validateTrustedUpgradeURL("https://" + host + "/file"); rpcErr != nil {
			t.Fatalf("expected trusted host %s allowed, got %+v", host, rpcErr)
		}
	}

	// Real TLS redirect test: github.com -> evil.example.com must be rejected;
	// github.com -> objects.githubusercontent.com must succeed.
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-evil":
			http.Redirect(w, r, "https://evil.example.com/payload", http.StatusFound)
		case "/redirect-trusted":
			http.Redirect(w, r, "https://objects.githubusercontent.com/payload", http.StatusFound)
		case "/payload":
			_, _ = w.Write([]byte("trusted-payload"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	baseTransport := ts.Client().Transport.(*http.Transport).Clone()
	baseTransport.TLSClientConfig.InsecureSkipVerify = true
	baseTransport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
	}

	_, err := fetchTrustedUpgradeBytesWithTransport(context.Background(), "https://github.com/redirect-evil", "", baseTransport)
	var rpcErr *remote.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != "untrusted_download_host" {
		t.Fatalf("expected untrusted_download_host on evil redirect, got %v", err)
	}

	got, err := fetchTrustedUpgradeBytesWithTransport(context.Background(), "https://github.com/redirect-trusted", "", baseTransport)
	if err != nil || string(got) != "trusted-payload" {
		t.Fatalf("trusted redirect failed: got=%q err=%v", string(got), err)
	}
}

func TestNodeCLIUpgradeChecksumMismatchAndConflictingSumsFailClosed(t *testing.T) {
	h := startPairedHubHarness(t)
	const targetVer = "1.2.4"
	asset := officialInferyarddAssetName(targetVer, runtime.GOOS, runtime.GOARCH)
	sumsURL, binURL := officialInferyarddReleaseURLs(targetVer, asset)

	goodBytes := []byte("real-binary-payload")
	goodSum := sha256.Sum256(goodBytes)
	goodHex := hex.EncodeToString(goodSum[:])
	badHex := strings.Repeat("a", 64)

	// 1. Checksum mismatch must fail closed without creating staged binary.
	agentMismatch, err := NewAgent(AgentOptions{
		StateDir:      h.stateDir,
		CLIVersion:    "0.0.45",
		UpgradeSkipUV: true,
		UpgradeFetcher: func(_ context.Context, rawURL, _ string) ([]byte, error) {
			switch rawURL {
			case sumsURL:
				return []byte(fmt.Sprintf("%s  ./%s\n", badHex, asset)), nil
			case binURL:
				return goodBytes, nil
			default:
				return nil, fmt.Errorf("unexpected url %s", rawURL)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	raw, _ := json.Marshal(map[string]any{"version": targetVer})
	_, rpcErr := agentMismatch.handleNodeCLIUpgrade(context.Background(), raw)
	if rpcErr == nil || rpcErr.Code != "runtime_checksum_mismatch" {
		t.Fatalf("expected runtime_checksum_mismatch, got %+v", rpcErr)
	}
	if _, statErr := os.Lstat(filepath.Join(h.stateDir, "runtime", targetVer)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("staged dir must not be written on checksum mismatch, statErr=%v", statErr)
	}

	// 2. Conflicting duplicate entries in SHA256SUMS must be rejected.
	conflicting := fmt.Sprintf("%s  *%s\r\n%s  ./%s\r\n", goodHex, asset, badHex, asset)
	if _, sumErr := parseUpgradeSHA256Sums([]byte(conflicting), asset); sumErr == nil || sumErr.Code != "runtime_checksum_mismatch" {
		t.Fatalf("expected runtime_checksum_mismatch for conflicting sums, got %+v", sumErr)
	}

	// 3. Missing asset in SHA256SUMS must fail closed.
	missing := fmt.Sprintf("# comment\n%s  other-asset\n", goodHex)
	if _, sumErr := parseUpgradeSHA256Sums([]byte(missing), asset); sumErr == nil || sumErr.Code != "cli_upgrade_failed" {
		t.Fatalf("expected cli_upgrade_failed for missing asset, got %+v", sumErr)
	}

	// 4. Valid CRLF + binary asterisk prefix parses cleanly.
	validSums := fmt.Sprintf("# release sums\r\n%s  *%s\r\n", strings.ToUpper(goodHex), asset)
	parsed, sumErr := parseUpgradeSHA256Sums([]byte(validSums), asset)
	if sumErr != nil || parsed != goodHex {
		t.Fatalf("parseUpgradeSHA256Sums valid = (%q, %+v), want %q", parsed, sumErr, goodHex)
	}
}

func TestNodeCLIUpgradeRefusesSymlinkUnderRuntime(t *testing.T) {
	outside := t.TempDir()
	stateDir := t.TempDir()
	runtimeLink := filepath.Join(stateDir, "runtime")
	if err := os.Symlink(outside, runtimeLink); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatalf("create runtime symlink: %v", err)
	}
	if _, rpcErr := stageUpgradeBinary(stateDir, "1.2.4", []byte("bin")); rpcErr == nil || rpcErr.Code != "runtime_symlink_refused" {
		t.Fatalf("expected runtime_symlink_refused for runtime symlink, got %+v", rpcErr)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("upgrade must not write through runtime symlink, outside=%v", entries)
	}

	// Also refuse symlink at runtime/<ver>.
	stateDir2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stateDir2, "runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(stateDir2, "runtime", "1.2.4")); err != nil {
		t.Fatalf("create version symlink: %v", err)
	}
	if _, rpcErr := stageUpgradeBinary(stateDir2, "1.2.4", []byte("bin")); rpcErr == nil || rpcErr.Code != "runtime_symlink_refused" {
		t.Fatalf("expected runtime_symlink_refused for version dir symlink, got %+v", rpcErr)
	}
	entries, _ = os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("upgrade must not write through version symlink, outside=%v", entries)
	}
}

func TestNodeCLIUpgradeMigrationJSONAndHelpers(t *testing.T) {
	// 1. Absent migration.json must NOT be created.
	dirAbsent := t.TempDir()
	if rpcErr := updateMigrationStagedBinaryIfExists(dirAbsent, "/tmp/inferyardd"); rpcErr != nil {
		t.Fatalf("updateMigrationStagedBinaryIfExists(absent): %+v", rpcErr)
	}
	if _, err := os.Lstat(filepath.Join(dirAbsent, MigrationFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("migration.json must not be created when absent, err=%v", err)
	}

	// 2. Existing migration.json updates staged_binary and preserves 64-bit candidate_start_ticks.
	dirPresent := t.TempDir()
	const wantTicks int64 = 134412347895173683 // low 4 bits non-zero; float64 would round to ...680
	migPath := filepath.Join(dirPresent, MigrationFileName)
	initial := fmt.Sprintf(`{"migration_id":"mig-1","state":"committed","candidate_pid":4648,"candidate_start_ticks":%d,"staged_binary":"/old/bin"}`+"\n", wantTicks)
	if err := os.WriteFile(migPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if rpcErr := updateMigrationStagedBinaryIfExists(dirPresent, "/new/runtime/1.2.4/inferyardd"); rpcErr != nil {
		t.Fatalf("updateMigrationStagedBinaryIfExists(present): %+v", rpcErr)
	}
	raw, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc["staged_binary"] != "/new/runtime/1.2.4/inferyardd" {
		t.Fatalf("staged_binary not updated: %+v", doc)
	}
	gotNum, ok := doc["candidate_start_ticks"].(json.Number)
	if !ok || gotNum.String() != fmt.Sprintf("%d", wantTicks) {
		t.Fatalf("candidate_start_ticks lost precision: got %#v want %d", doc["candidate_start_ticks"], wantTicks)
	}

	// 3. Explicit HubAddrs preserved in spawn args; omitted otherwise.
	h := startPairedHubHarness(t)
	defaultAgent, err := NewAgent(AgentOptions{StateDir: h.stateDir})
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := []string{"node", "connect", "--state-dir", h.stateDir}
	if got := defaultAgent.buildUpgradedAgentArgs(); !slices.Equal(got, wantDefault) {
		t.Fatalf("default args = %v, want %v", got, wantDefault)
	}
	overrideAgent, err := NewAgent(AgentOptions{
		StateDir: h.stateDir,
		HubAddrs: []string{"127.0.0.1:48860", "10.0.0.2:48861"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantOverride := []string{"node", "connect", "--state-dir", h.stateDir, "--hub", "127.0.0.1:48860", "--hub", "10.0.0.2:48861"}
	if got := overrideAgent.buildUpgradedAgentArgs(); !slices.Equal(got, wantOverride) {
		t.Fatalf("override args = %v, want %v", got, wantOverride)
	}

	// 4. UV tool prefix detection and proxy env helper.
	fakeToolDir := t.TempDir()
	t.Setenv("UV_TOOL_DIR", fakeToolDir)
	managedPy := filepath.Join(fakeToolDir, "inferyard", "bin", "python3")
	if !isUVManagedInferyardPython(context.Background(), "/nonexistent/uv", managedPy) {
		t.Fatalf("expected %s to match UV_TOOL_DIR/inferyard", managedPy)
	}
	if isUVManagedInferyardPython(context.Background(), "/nonexistent/uv", "/usr/bin/python3") {
		t.Fatal("system python must not be treated as uv tool install")
	}
	env := envWithOptionalProxy([]string{"PATH=/bin", "HTTPS_PROXY=http://old:1", "http_proxy=http://old:2"}, "http://new:7890")
	if !slices.Contains(env, "HTTPS_PROXY=http://new:7890") || slices.Contains(env, "HTTPS_PROXY=http://old:1") {
		t.Fatalf("unexpected proxy env: %v", env)
	}
}
