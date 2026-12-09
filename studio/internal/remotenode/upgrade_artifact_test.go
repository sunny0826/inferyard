package remotenode

import (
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
	"strings"
	"testing"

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
