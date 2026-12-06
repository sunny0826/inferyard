package core

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseWindowsProxyServer(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"http://127.0.0.1:7890/", "http://127.0.0.1:7890"},
		{"http=127.0.0.1:7890;https=127.0.0.1:7891", "http://127.0.0.1:7891"},
		{"socks=127.0.0.1:1080;http=127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"socks=127.0.0.1:1080", ""},
		{"http://user:pass@127.0.0.1:7890", ""},
		{"http://127.0.0.1:7890/pac.js", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseWindowsProxyServer(tc.raw); got != tc.want {
			t.Errorf("parseWindowsProxyServer(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestParseDarwinScutilProxy(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantOrigin string
		wantBypass []string
	}{
		{
			name: "prefers https over http and preserves exceptions list",
			raw: `<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : *.local
    2 : github.com
    3 : <local>
    4 : 192.168.*
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7898
  SOCKSProxy : 127.0.0.1
}`,
			wantOrigin: "http://127.0.0.1:7897",
			wantBypass: []string{"127.0.0.1", "*.local", "github.com", "<local>", "192.168.*"},
		},
		{
			name: "falls back to http when https disabled",
			raw: `<dictionary> {
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 0
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
}`,
			wantOrigin: "http://127.0.0.1:7890",
		},
		{
			name: "ignores socks-only config",
			raw: `<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 1080
  SOCKSProxy : 127.0.0.1
}`,
			wantOrigin: "",
		},
		{
			name: "supports ipv6 host",
			raw: `<dictionary> {
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : ::1
}`,
			wantOrigin: "http://[::1]:7897",
		},
		{
			name: "ignores nested dictionary keys",
			raw: `<dictionary> {
  Nested : <dictionary> {
    HTTPSEnable : 1
    HTTPSPort : 7897
    HTTPSProxy : 127.0.0.1
  }
  HTTPEnable : 0
}`,
			wantOrigin: "",
		},
		{
			name:       "empty output",
			raw:        "",
			wantOrigin: "",
		},
	}
	for _, tc := range cases {
		got := parseDarwinScutilProxy(tc.raw)
		if got.Origin != tc.wantOrigin {
			t.Errorf("%s: Origin = %q, want %q", tc.name, got.Origin, tc.wantOrigin)
		}
		if len(got.Bypass) != len(tc.wantBypass) {
			t.Errorf("%s: Bypass = %v, want %v", tc.name, got.Bypass, tc.wantBypass)
			continue
		}
		for i := range tc.wantBypass {
			if got.Bypass[i] != tc.wantBypass[i] {
				t.Errorf("%s: Bypass[%d] = %q, want %q", tc.name, i, got.Bypass[i], tc.wantBypass[i])
			}
		}
	}
}

func TestSystemFallbackProxyFuncNoProxyAndSubprocessCleanup(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	liveOrigin := "http://" + ln.Addr().String()

	if !isLoopbackProxyReachable(liveOrigin, 200*time.Millisecond) {
		_ = ln.Close()
		t.Fatalf("expected %s to be reachable", liveOrigin)
	}

	origReader := osDownloadProxyReader
	t.Cleanup(func() { osDownloadProxyReader = origReader })
	osDownloadProxyReader = func() osDownloadProxyConfig {
		return osDownloadProxyConfig{
			Origin: liveOrigin,
			Bypass: []string{"*.local", "direct.example.org", "<local>", "192.168.*"},
		}
	}

	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("no_proxy", "")
	t.Setenv("NO_PROXY", ".github.com,modelscope.cn:443,10.0.0.0/8")
	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "")

	ghReq, _ := http.NewRequest(http.MethodGet, "https://github.com/PrismML-Eng/llama.cpp/releases/download/v1/win.zip", nil)
	gotProxy, err := systemFallbackProxyFunc(ghReq)
	if err != nil || gotProxy == nil || gotProxy.String() != liveOrigin {
		_ = ln.Close()
		t.Fatalf("systemFallbackProxyFunc(github.com) = (%v, %v), want %s", gotProxy, err, liveOrigin)
	}

	for _, bypassURL := range []string{
		"https://api.github.com/repos/sunny0826/inferyard/releases/latest",
		"https://modelscope.cn/models/qwen/resolve/master/a.gguf",
		"https://cdn.modelscope.cn/file.gguf",
		"http://10.1.2.3:8080/internal",
		"http://127.0.0.1:18080/v1/models",
		"http://localhost:8080/health",
		"https://example.test/archive.zip",
		"https://direct.example.org/releases/latest",
		"http://mybox.local/api",
		"http://intranet:8080/status",
		"http://192.168.1.50:8000/v1",
	} {
		req, _ := http.NewRequest(http.MethodGet, bypassURL, nil)
		p, err := systemFallbackProxyFunc(req)
		if err != nil || p != nil {
			_ = ln.Close()
			t.Fatalf("systemFallbackProxyFunc(%q) = (%v, %v), want nil", bypassURL, p, err)
		}
	}

	// OS ExceptionsList bare hosts are exact matches (subdomains require *.domain), matching Apple CFNetwork.
	subDirectReq, _ := http.NewRequest(http.MethodGet, "https://sub.direct.example.org/file.dmg", nil)
	if p, err := systemFallbackProxyFunc(subDirectReq); err != nil || p == nil || p.String() != liveOrigin {
		_ = ln.Close()
		t.Fatalf("systemFallbackProxyFunc(sub.direct.example.org) = (%v, %v), want %s", p, err, liveOrigin)
	}

	// Verify github.com (exact) vs *.github.com (subdomain) routing against api.github.com without env NO_PROXY.
	t.Setenv("NO_PROXY", "")
	osDownloadProxyReader = func() osDownloadProxyConfig {
		return osDownloadProxyConfig{Origin: liveOrigin, Bypass: []string{"github.com"}}
	}
	apiGHReq, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/sunny0826/inferyard/releases/latest", nil)
	if p, err := systemFallbackProxyFunc(ghReq); err != nil || p != nil {
		_ = ln.Close()
		t.Fatalf("systemFallbackProxyFunc(github.com with exact bypass) = (%v, %v), want nil", p, err)
	}
	if p, err := systemFallbackProxyFunc(apiGHReq); err != nil || p == nil || p.String() != liveOrigin {
		_ = ln.Close()
		t.Fatalf("systemFallbackProxyFunc(api.github.com with exact github.com bypass) = (%v, %v), want %s", p, err, liveOrigin)
	}
	osDownloadProxyReader = func() osDownloadProxyConfig {
		return osDownloadProxyConfig{Origin: liveOrigin, Bypass: []string{"*.github.com"}}
	}
	if p, err := systemFallbackProxyFunc(apiGHReq); err != nil || p != nil {
		_ = ln.Close()
		t.Fatalf("systemFallbackProxyFunc(api.github.com with *.github.com bypass) = (%v, %v), want nil", p, err)
	}
	osDownloadProxyReader = func() osDownloadProxyConfig {
		return osDownloadProxyConfig{
			Origin: liveOrigin,
			Bypass: []string{"*.local", "direct.example.org", "<local>", "192.168.*"},
		}
	}
	t.Setenv("NO_PROXY", ".github.com,modelscope.cn:443,10.0.0.0/8")

	subEnv := applyInstallProxyConfigEnv([]string{"PATH=/usr/bin", "NO_PROXY=existing.internal"}, effectiveSubprocessProxyConfig(""))
	gotNoProxy := ""
	for _, item := range subEnv {
		if strings.HasPrefix(item, "NO_PROXY=") {
			gotNoProxy = strings.TrimPrefix(item, "NO_PROXY=")
		}
	}
	if !strings.Contains(gotNoProxy, "existing.internal") || !strings.Contains(gotNoProxy, ".local") || !strings.Contains(gotNoProxy, "direct.example.org") ||
		strings.Contains(gotNoProxy, "<local>") || strings.Contains(gotNoProxy, "192.168.*") {
		_ = ln.Close()
		t.Fatalf("unexpected merged subprocess NO_PROXY=%q", gotNoProxy)
	}

	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "1")
	if p, err := systemFallbackProxyFunc(ghReq); err != nil || p != nil {
		_ = ln.Close()
		t.Fatalf("expected INFERYARD_NO_SYSTEM_PROXY=1 to disable auto proxy, got (%v, %v)", p, err)
	}
	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "")

	_ = ln.Close()
	if isLoopbackProxyReachable(liveOrigin, 100*time.Millisecond) {
		t.Fatalf("expected closed loopback listener %s to report unreachable", liveOrigin)
	}
	if p, err := systemFallbackProxyFunc(ghReq); err != nil || p != nil {
		t.Fatalf("expected stale closed loopback proxy to be skipped, got (%v, %v)", p, err)
	}

	cleaned := applyInstallProxyEnv([]string{
		"PATH=/usr/bin",
		"HTTPS_PROXY=" + liveOrigin,
		"http_proxy=" + liveOrigin,
		"ALL_PROXY=socks5://127.0.0.1:1080",
	}, "")
	for _, item := range cleaned {
		if strings.Contains(strings.ToUpper(item), "PROXY=") {
			t.Fatalf("expected stale proxy env vars stripped when resolved proxy is empty, got %q", item)
		}
	}
}
