package core

import (
	"net"
	"net/http"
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

func TestSystemFallbackProxyFuncAndLoopbackLiveness(t *testing.T) {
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
	osDownloadProxyReader = func() string { return liveOrigin }

	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "")

	extReq, _ := http.NewRequest(http.MethodGet, "https://github.com/PrismML-Eng/llama.cpp/releases/download/v1/win.zip", nil)
	gotProxy, err := systemFallbackProxyFunc(extReq)
	if err != nil || gotProxy == nil || gotProxy.String() != liveOrigin {
		_ = ln.Close()
		t.Fatalf("systemFallbackProxyFunc(github) = (%v, %v), want %s", gotProxy, err, liveOrigin)
	}

	for _, bypassURL := range []string{
		"http://127.0.0.1:18080/v1/models",
		"http://localhost:8080/health",
		"https://example.test/archive.zip",
	} {
		req, _ := http.NewRequest(http.MethodGet, bypassURL, nil)
		p, err := systemFallbackProxyFunc(req)
		if err != nil || p != nil {
			_ = ln.Close()
			t.Fatalf("systemFallbackProxyFunc(%q) = (%v, %v), want nil", bypassURL, p, err)
		}
	}

	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "1")
	if p, err := systemFallbackProxyFunc(extReq); err != nil || p != nil {
		_ = ln.Close()
		t.Fatalf("expected INFERYARD_NO_SYSTEM_PROXY=1 to disable auto proxy, got (%v, %v)", p, err)
	}
	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "")

	_ = ln.Close()
	if isLoopbackProxyReachable(liveOrigin, 100*time.Millisecond) {
		t.Fatalf("expected closed loopback listener %s to report unreachable", liveOrigin)
	}
	if p, err := systemFallbackProxyFunc(extReq); err != nil || p != nil {
		t.Fatalf("expected stale closed loopback proxy to be skipped, got (%v, %v)", p, err)
	}
}
