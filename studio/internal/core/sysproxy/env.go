package sysproxy

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type installProxyCtxKey struct{}

// Validate reports whether raw is empty or a valid HTTP(S) proxy origin without
// userinfo, path, query, or fragment.
func Validate(raw string) bool {
	if raw == "" {
		return true
	}
	if !isPrintableASCII(raw) || strings.ContainsAny(raw, "?#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.User != nil || strings.Contains(u.Host, "@") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	if port := u.Port(); port != "" {
		for _, r := range port {
			if r < '0' || r > '9' {
				return false
			}
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

func isPrintableASCII(s string) bool {
	for _, r := range s {
		if r < 33 || r >= 127 {
			return false
		}
	}
	return true
}

// WithInstallProxy attaches a validated proxy URL to ctx for install HTTP/subprocess calls.
func WithInstallProxy(ctx context.Context, proxy string) context.Context {
	if trimmed := strings.TrimSpace(proxy); trimmed != "" && Validate(trimmed) {
		return context.WithValue(ctx, installProxyCtxKey{}, trimmed)
	}
	return ctx
}

// InstallProxyFromContext returns the install proxy previously attached via WithInstallProxy.
func InstallProxyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	proxy, _ := ctx.Value(installProxyCtxKey{}).(string)
	return proxy
}

// FilterEnvKeys strips all environment entries matching any key in drop (case-insensitive).
func FilterEnvKeys(environ []string, drop ...string) []string {
	dropSet := make(map[string]bool, len(drop))
	for _, k := range drop {
		dropSet[strings.ToUpper(k)] = true
	}
	filtered := make([]string, 0, len(environ)+6)
	for _, entry := range environ {
		if k, _, ok := strings.Cut(entry, "="); ok && dropSet[strings.ToUpper(k)] {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

// ApplyInstallProxyEnv replaces HTTP/HTTPS/ALL proxy variables in environ with proxy (or clears them when empty).
func ApplyInstallProxyEnv(environ []string, proxy string) []string {
	trimmed := strings.TrimSpace(proxy)
	filtered := FilterEnvKeys(environ, "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY")
	if trimmed == "" {
		return filtered
	}
	return append(filtered,
		"HTTP_PROXY="+trimmed, "HTTPS_PROXY="+trimmed, "ALL_PROXY="+trimmed,
		"http_proxy="+trimmed, "https_proxy="+trimmed, "all_proxy="+trimmed,
	)
}

// ApplyInstallProxyConfigEnv applies cfg.Origin and merges sanitized cfg.Bypass rules into NO_PROXY/no_proxy.
func ApplyInstallProxyConfigEnv(environ []string, cfg Config) []string {
	env := ApplyInstallProxyEnv(environ, cfg.Origin)
	extra := SanitizeSubprocessNoProxy(cfg.Bypass)
	if strings.TrimSpace(cfg.Origin) == "" || len(extra) == 0 {
		return env
	}
	var merged []string
	seen := map[string]bool{}
	addRule := func(raw string) {
		if rule := strings.TrimSpace(raw); rule != "" {
			if key := strings.ToLower(rule); !seen[key] {
				seen[key] = true
				merged = append(merged, rule)
			}
		}
	}
	filtered := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "NO_PROXY") {
			for part := range strings.SplitSeq(v, ",") {
				addRule(part)
			}
			continue
		}
		filtered = append(filtered, entry)
	}
	for _, rule := range extra {
		addRule(rule)
	}
	if len(merged) == 0 {
		return filtered
	}
	joined := strings.Join(merged, ",")
	return append(filtered, "NO_PROXY="+joined, "no_proxy="+joined)
}

// StripInstallColorEnv clears ANSI color forcing variables and sets NO_COLOR=1.
func StripInstallColorEnv(environ []string) []string {
	return append(FilterEnvKeys(environ, "FORCE_COLOR", "CLICOLOR_FORCE", "CLICOLOR", "UV_COLOR", "NO_COLOR"), "NO_COLOR=1")
}

// DefaultInstallHTTPDo executes req using the context install proxy if set, falling back to FallbackProxyFunc.
func DefaultInstallHTTPDo(req *http.Request) (*http.Response, error) {
	proxyFn := FallbackProxyFunc
	if proxy := InstallProxyFromContext(req.Context()); proxy != "" {
		if proxyURL, err := url.Parse(proxy); err == nil {
			proxyFn = http.ProxyURL(proxyURL)
		}
	}
	tr := &http.Transport{Proxy: proxyFn}
	defer tr.CloseIdleConnections()
	return (&http.Client{Transport: tr}).Do(req)
}
