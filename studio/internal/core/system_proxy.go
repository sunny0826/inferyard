package core

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var envProxyKeys = [...]string{
	"HTTPS_PROXY",
	"https_proxy",
	"HTTP_PROXY",
	"http_proxy",
	"ALL_PROXY",
	"all_proxy",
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
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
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
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	byProto := map[string]string{}
	bare := ""
	for _, part := range strings.Split(text, ";") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		eqPos := strings.IndexByte(entry, '=')
		schemePos := strings.Index(entry, "://")
		if eqPos > 0 && (schemePos == -1 || eqPos < schemePos) {
			proto := strings.ToLower(strings.TrimSpace(entry[:eqPos]))
			val := strings.TrimSpace(entry[eqPos+1:])
			if proto != "" && val != "" {
				if _, exists := byProto[proto]; !exists {
					byProto[proto] = val
				}
			}
		} else if bare == "" {
			bare = entry
		}
	}
	chosen := byProto["https"]
	if chosen == "" {
		chosen = byProto["http"]
	}
	if chosen == "" {
		chosen = bare
	}
	return normalizeCandidateProxyOrigin(chosen)
}

type osDownloadProxyConfig struct {
	Origin string
	Bypass []string
}

func formatProxyHostPort(host, port string) string {
	h := strings.TrimSpace(host)
	p := strings.TrimSpace(port)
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
	depth := 0
	inExceptions := false
	exceptionsDepth := 0
	for _, line := range strings.Split(raw, "\n") {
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
		if depth == 1 && opens {
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				if strings.TrimSpace(trimmed[:idx]) == "ExceptionsList" {
					inExceptions = true
					exceptionsDepth = depth + 1
				}
			}
		} else if depth == 1 && !opens {
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				key := strings.TrimSpace(trimmed[:idx])
				val := strings.TrimSpace(trimmed[idx+1:])
				if key != "" && val != "" {
					fields[key] = val
				}
			}
		} else if inExceptions && depth == exceptionsDepth && !opens {
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				if val := strings.TrimSpace(trimmed[idx+1:]); val != "" {
					bypass = append(bypass, val)
				}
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
		raw := getenv(key)
		if raw == "" {
			continue
		}
		if normalized := normalizeCandidateProxyOrigin(raw); normalized != "" {
			return normalized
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
	if host == "" || isLoopbackHost(host) {
		return true
	}
	return strings.HasSuffix(host, ".test") ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".invalid")
}

var (
	osDownloadProxyReader  = readOSDownloadProxy
	proxyReachabilityProbe = func(origin string) bool {
		return isLoopbackProxyReachable(origin, 150*time.Millisecond)
	}
)

func hasWildcardNoProxy(getenv func(string) string) bool {
	raw := strings.TrimSpace(getenv("NO_PROXY"))
	if raw == "" {
		raw = strings.TrimSpace(getenv("no_proxy"))
	}
	for _, token := range strings.Split(raw, ",") {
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

func detectSystemDownloadProxy() string {
	return detectSystemDownloadProxyConfig().Origin
}

func effectiveSubprocessProxyConfig(explicit string) osDownloadProxyConfig {
	trimmed := strings.TrimSpace(explicit)
	if trimmed != "" && ValidateDownloadProxy(trimmed) {
		return osDownloadProxyConfig{Origin: trimmed}
	}
	return detectSystemDownloadProxyConfig()
}

func effectiveSubprocessProxy(explicit string) string {
	return effectiveSubprocessProxyConfig(explicit).Origin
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
		key := strings.ToLower(rule)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, rule)
	}
	return out
}

func matchesNoProxy(target *url.URL, getenv func(string) string) bool {
	if target == nil {
		return true
	}
	raw := strings.TrimSpace(getenv("NO_PROXY"))
	if raw == "" {
		raw = strings.TrimSpace(getenv("no_proxy"))
	}
	if raw == "" {
		return false
	}
	return matchesNoProxyList(target, strings.Split(raw, ","))
}

func matchesNoProxyList(target *url.URL, rules []string) bool {
	if target == nil {
		return true
	}
	if len(rules) == 0 {
		return false
	}
	host := strings.ToLower(target.Hostname())
	port := target.Port()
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
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if rule == "<local>" {
			if host != "" && !strings.Contains(host, ".") && targetIP == nil {
				return true
			}
			continue
		}
		if strings.HasSuffix(rule, ".*") {
			prefix := strings.TrimSuffix(rule, "*")
			if prefix != "" && strings.HasPrefix(host, prefix) {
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
		ruleHost, rulePort := rule, ""
		if h, p, err := net.SplitHostPort(rule); err == nil {
			ruleHost, rulePort = strings.Trim(h, "[]"), p
		} else {
			ruleHost = strings.Trim(ruleHost, "[]")
		}
		if rulePort != "" && port != rulePort {
			continue
		}
		if strings.HasPrefix(ruleHost, "*.") || strings.HasPrefix(ruleHost, ".") {
			sub := strings.TrimPrefix(strings.TrimPrefix(ruleHost, "*"), ".")
			if sub != "" && strings.HasSuffix(host, "."+sub) {
				return true
			}
			continue
		}
		if ruleHost != "" && (host == ruleHost || strings.HasSuffix(host, "."+ruleHost)) {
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
	if cfg.Origin == "" || matchesNoProxyList(req.URL, cfg.Bypass) {
		return nil, nil
	}
	return url.Parse(cfg.Origin)
}
