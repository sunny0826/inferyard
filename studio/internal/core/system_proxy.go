package core

import (
	"cmp"
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type osDownloadProxyConfig struct {
	Origin string
	Bypass []string
}

type installProxyCtxKey struct{}

var (
	envProxyKeys           = [...]string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"}
	osDownloadProxyReader  = readOSDownloadProxy
	proxyReachabilityProbe = func(origin string) bool { return isLoopbackProxyReachable(origin, 150*time.Millisecond) }
)

func withInstallProxy(ctx context.Context, proxy string) context.Context {
	if trimmed := strings.TrimSpace(proxy); trimmed != "" && ValidateDownloadProxy(trimmed) {
		return context.WithValue(ctx, installProxyCtxKey{}, trimmed)
	}
	return ctx
}

func installProxyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	proxy, _ := ctx.Value(installProxyCtxKey{}).(string)
	return proxy
}

func filterEnvKeys(environ []string, drop ...string) []string {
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

func applyInstallProxyEnv(environ []string, proxy string) []string {
	trimmed := strings.TrimSpace(proxy)
	filtered := filterEnvKeys(environ, "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY")
	if trimmed == "" {
		return filtered
	}
	return append(filtered,
		"HTTP_PROXY="+trimmed, "HTTPS_PROXY="+trimmed, "ALL_PROXY="+trimmed,
		"http_proxy="+trimmed, "https_proxy="+trimmed, "all_proxy="+trimmed,
	)
}

func applyInstallProxyConfigEnv(environ []string, cfg osDownloadProxyConfig) []string {
	env := applyInstallProxyEnv(environ, cfg.Origin)
	extra := sanitizeSubprocessNoProxy(cfg.Bypass)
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

func stripInstallColorEnv(environ []string) []string {
	return append(filterEnvKeys(environ, "FORCE_COLOR", "CLICOLOR_FORCE", "CLICOLOR", "UV_COLOR", "NO_COLOR"), "NO_COLOR=1")
}

func defaultInstallHTTPDo(req *http.Request) (*http.Response, error) {
	proxyFn := systemFallbackProxyFunc
	if proxy := installProxyFromContext(req.Context()); proxy != "" {
		if proxyURL, err := url.Parse(proxy); err == nil {
			proxyFn = http.ProxyURL(proxyURL)
		}
	}
	tr := &http.Transport{Proxy: proxyFn}
	defer tr.CloseIdleConnections()
	return (&http.Client{Transport: tr}).Do(req)
}

func normalizeCandidateProxyOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	trimmed = strings.TrimRight(trimmed, "/")
	if !ValidateDownloadProxy(trimmed) {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

func parseWindowsProxyServer(raw string) string {
	txt := strings.TrimSpace(raw)
	if txt == "" {
		return ""
	}
	byProto, bare := map[string]string{}, ""
	for part := range strings.SplitSeq(txt, ";") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		eqPos, schemePos := strings.IndexByte(entry, '='), strings.Index(entry, "://")
		if eqPos > 0 && (schemePos == -1 || eqPos < schemePos) {
			proto, val := strings.ToLower(strings.TrimSpace(entry[:eqPos])), strings.TrimSpace(entry[eqPos+1:])
			if proto != "" && val != "" {
				if _, exists := byProto[proto]; !exists {
					byProto[proto] = val
				}
			}
		} else if bare == "" {
			bare = entry
		}
	}
	return normalizeCandidateProxyOrigin(cmp.Or(byProto["https"], byProto["http"], bare))
}

func formatProxyHostPort(host, port string) string {
	h, p := strings.TrimSpace(host), strings.TrimSpace(port)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "://") {
		return normalizeCandidateProxyOrigin(h)
	}
	if p != "" && p != "0" {
		return normalizeCandidateProxyOrigin(net.JoinHostPort(strings.Trim(h, "[]"), p))
	}
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		h = "[" + h + "]"
	}
	return normalizeCandidateProxyOrigin(h)
}

func parseDarwinScutilProxy(raw string) osDownloadProxyConfig {
	fields := map[string]string{}
	var bypass []string
	depth, exceptionsDepth, inExceptions := 0, 0, false
	for line := range strings.SplitSeq(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "}") {
			if inExceptions && depth == exceptionsDepth {
				inExceptions = false
			}
			if depth > 0 {
				depth--
			}
			continue
		}
		opens := strings.HasSuffix(trimmed, "{")
		if key, val, ok := strings.Cut(trimmed, ":"); ok && key != "" {
			k, v := strings.TrimSpace(key), strings.TrimSpace(val)
			switch {
			case depth == 1 && opens && k == "ExceptionsList":
				inExceptions, exceptionsDepth = true, depth+1
			case depth == 1 && !opens && k != "" && v != "":
				fields[k] = v
			case inExceptions && depth == exceptionsDepth && !opens && v != "":
				bypass = append(bypass, v)
			}
		}
		if opens {
			depth++
		}
	}
	origin := ""
	if fields["HTTPSEnable"] == "1" {
		origin = formatProxyHostPort(fields["HTTPSProxy"], fields["HTTPSPort"])
	}
	if origin == "" && fields["HTTPEnable"] == "1" {
		origin = formatProxyHostPort(fields["HTTPProxy"], fields["HTTPPort"])
	}
	if origin == "" {
		return osDownloadProxyConfig{}
	}
	return osDownloadProxyConfig{Origin: origin, Bypass: bypass}
}

func detectEnvDownloadProxy(getenv func(string) string) string {
	for _, key := range envProxyKeys {
		if raw := getenv(key); raw != "" {
			if normalized := normalizeCandidateProxyOrigin(raw); normalized != "" {
				return normalized
			}
		}
	}
	return ""
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	return lower == "127.0.0.1" || lower == "localhost" || lower == "::1"
}

func isLoopbackProxyReachable(proxyOrigin string, timeout time.Duration) bool {
	u, err := url.Parse(proxyOrigin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if !isLoopbackHost(host) {
		return true
	}
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func shouldBypassAutoProxy(target *url.URL) bool {
	if target == nil {
		return true
	}
	host := strings.ToLower(target.Hostname())
	return host == "" || isLoopbackHost(host) || strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".invalid")
}

func hasWildcardNoProxy(getenv func(string) string) bool {
	for token := range strings.SplitSeq(cmp.Or(strings.TrimSpace(getenv("NO_PROXY")), strings.TrimSpace(getenv("no_proxy"))), ",") {
		if strings.TrimSpace(token) == "*" {
			return true
		}
	}
	return false
}

func detectSystemDownloadProxyConfig() osDownloadProxyConfig {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("INFERYARD_NO_SYSTEM_PROXY"))) {
	case "1", "true", "yes":
		return osDownloadProxyConfig{}
	}
	if hasWildcardNoProxy(os.Getenv) {
		return osDownloadProxyConfig{}
	}
	if envProxy := detectEnvDownloadProxy(os.Getenv); envProxy != "" && proxyReachabilityProbe(envProxy) {
		return osDownloadProxyConfig{Origin: envProxy}
	}
	if osCfg := osDownloadProxyReader(); osCfg.Origin != "" && proxyReachabilityProbe(osCfg.Origin) {
		return osCfg
	}
	return osDownloadProxyConfig{}
}

func effectiveSubprocessProxyConfig(explicit string) osDownloadProxyConfig {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" && ValidateDownloadProxy(trimmed) {
		return osDownloadProxyConfig{Origin: trimmed}
	}
	return detectSystemDownloadProxyConfig()
}

func sanitizeSubprocessNoProxy(rules []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range rules {
		rule := strings.TrimSpace(raw)
		if rule == "" || strings.EqualFold(rule, "<local>") || strings.HasSuffix(rule, ".*") {
			continue
		}
		if strings.HasPrefix(rule, "*.") {
			rule = "." + strings.TrimPrefix(rule, "*.")
		}
		if rule == "" || rule == "." || strings.ContainsAny(rule, ",\r\n") {
			continue
		}
		if key := strings.ToLower(rule); !seen[key] {
			seen[key] = true
			out = append(out, rule)
		}
	}
	return out
}

func matchesNoProxy(target *url.URL, getenv func(string) string) bool {
	if target == nil {
		return true
	}
	raw := cmp.Or(strings.TrimSpace(getenv("NO_PROXY")), strings.TrimSpace(getenv("no_proxy")))
	return raw != "" && matchesNoProxyList(target, strings.Split(raw, ","), false)
}

func matchesNoProxyList(target *url.URL, rules []string, exactBareHost bool) bool {
	if target == nil {
		return true
	}
	if len(rules) == 0 {
		return false
	}
	host, port := strings.ToLower(target.Hostname()), target.Port()
	if port == "" {
		if strings.EqualFold(target.Scheme, "https") {
			port = "443"
		} else if strings.EqualFold(target.Scheme, "http") {
			port = "80"
		}
	}
	targetIP := net.ParseIP(host)
	for _, token := range rules {
		rule := strings.ToLower(strings.TrimSpace(token))
		switch {
		case rule == "":
			continue
		case rule == "*":
			return true
		case rule == "<local>":
			if host != "" && !strings.Contains(host, ".") && targetIP == nil {
				return true
			}
			continue
		case strings.HasSuffix(rule, ".*"):
			if prefix := strings.TrimSuffix(rule, "*"); prefix != "" && strings.HasPrefix(host, prefix) {
				return true
			}
			continue
		}
		if _, cidr, err := net.ParseCIDR(rule); err == nil {
			if targetIP != nil && cidr.Contains(targetIP) {
				return true
			}
			continue
		}
		ruleHost, rulePort := strings.Trim(rule, "[]"), ""
		if h, p, err := net.SplitHostPort(rule); err == nil {
			ruleHost, rulePort = strings.Trim(h, "[]"), p
		}
		if rulePort != "" && port != rulePort {
			continue
		}
		if strings.HasPrefix(ruleHost, "*.") || strings.HasPrefix(ruleHost, ".") {
			if sub := strings.TrimPrefix(strings.TrimPrefix(ruleHost, "*"), "."); sub != "" && strings.HasSuffix(host, "."+sub) {
				return true
			}
			continue
		}
		if ruleHost != "" && (host == ruleHost || (!exactBareHost && strings.HasSuffix(host, "."+ruleHost))) {
			return true
		}
	}
	return false
}

func systemFallbackProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || shouldBypassAutoProxy(req.URL) || matchesNoProxy(req.URL, os.Getenv) {
		return nil, nil
	}
	cfg := detectSystemDownloadProxyConfig()
	if cfg.Origin == "" || matchesNoProxyList(req.URL, cfg.Bypass, true) {
		return nil, nil
	}
	return url.Parse(cfg.Origin)
}
