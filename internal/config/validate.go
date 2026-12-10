package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"inferyard/internal/evidence"
)

var (
	urlAuthorityRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#"]+)`)
	envNameRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	secretKeyRe    = regexp.MustCompile(`(?:PASSWORD|PASSWD|SECRET|API_?KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_KEY|BEARER|MYSQL_PWD)|(?:^|_)TOKEN(?:$|_)`)

	credentialFlags = map[string]bool{
		"--api-key":      true,
		"--api-key-file": true,
		"--password":     true,
		"--token":        true,
		"-hft":           true,
		"--hf-token":     true,
	}

	powerPolicySources = map[string]bool{
		"macos.iokit.power-policy.v1": true,
		"macos.pmset.power-policy.v1": true,
	}
)

func hasEmbeddedURLCredentials(v string) bool {
	for _, m := range urlAuthorityRe.FindAllStringSubmatch(v, -1) {
		if strings.Contains(m[1], "@") {
			return true
		}
	}
	return false
}

// ValidateEndpoint mirrors contracts/endpoint.py:validate_endpoint.
// Rejects non-loopback hosts, embedded credentials, query/fragment, extra paths,
// whitespace, port 0, and non-http(s) schemes without echoing the URL.
func ValidateEndpoint(rawURL string) error {
	bad := &evidence.ContractError{
		Field:  "config.endpoint.url",
		Reason: "requires a loopback origin without credentials",
	}
	if rawURL == "" || strings.ContainsAny(rawURL, "?#") {
		return bad
	}
	for _, r := range rawURL {
		if unicode.IsSpace(r) {
			return bad
		}
	}
	parts, err := url.Parse(rawURL)
	if err != nil {
		return bad
	}
	if (parts.Scheme != "http" && parts.Scheme != "https") ||
		parts.User != nil ||
		parts.RawQuery != "" ||
		parts.Fragment != "" ||
		(parts.Path != "" && parts.Path != "/") ||
		strings.Contains(parts.Host, "@") {
		return bad
	}
	host := parts.Hostname()
	if host == "" {
		return bad
	}
	if portStr := parts.Port(); portStr != "" {
		for i := 0; i < len(portStr); i++ {
			if portStr[i] < '0' || portStr[i] > '9' {
				return bad
			}
		}
		port, pErr := strconv.Atoi(portStr)
		if pErr != nil || port < 1 || port > 65535 {
			return bad
		}
	}
	// Reject invalid non-numeric port syntax like http://localhost:invalid when url.Parse kept it.
	if idx := strings.LastIndex(parts.Host, ":"); idx >= 0 && !strings.HasSuffix(parts.Host, "]") {
		tail := parts.Host[idx+1:]
		if tail != "" {
			for i := 0; i < len(tail); i++ {
				if tail[i] < '0' || tail[i] > '9' {
					return bad
				}
			}
		}
	}
	if !strings.EqualFold(host, "localhost") {
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" {
			return bad
		}
		if addr.Is4In6() {
			addr = addr.Unmap()
		}
		if !addr.IsLoopback() {
			return bad
		}
	}
	return nil
}

// ValidateRuntimeConfig mirrors config/loader.py:validate_runtime_config.
func ValidateRuntimeConfig(cfg map[string]any) error {
	if err := requireInput(cfg, "config"); err != nil {
		return err
	}
	if err := validateConfigDocument("config", cfg); err != nil {
		return err
	}
	ep, _ := asMap(cfg["endpoint"])
	epURL, _ := ep["url"].(string)
	if err := ValidateEndpoint(epURL); err != nil {
		return err
	}
	eng, _ := asMap(cfg["engine"])
	args, _ := stringSlice(eng["startup_args"])
	for idx, arg := range args {
		opt, val, _ := strings.Cut(arg, "=")
		lowered := strings.ToLower(strings.TrimSpace(opt))
		if credentialFlags[lowered] ||
			strings.HasPrefix(lowered, "sk-") ||
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(val)), "sk-") ||
			hasEmbeddedURLCredentials(arg) {
			return &evidence.ContractError{
				Field:  fmt.Sprintf("config.engine.startup_args[%d]", idx),
				Reason: "credential arguments are not allowed; use a reference",
			}
		}
	}
	gen, _ := asMap(cfg["generation"])
	cond, _ := asMap(cfg["conditions"])
	maxTok, _ := asInt64(gen["max_tokens"])
	ctxSize, _ := asInt64(cond["context_size"])
	if maxTok > ctxSize {
		return &evidence.ContractError{
			Field:  "config.generation.max_tokens",
			Reason: "exceeds total context size",
		}
	}
	return nil
}

func validateConfigDocument(kindName string, cfg map[string]any) error {
	if err := validateConfigSchema(kindName, cfg); err != nil {
		return err
	}
	if IsLocalConfig(cfg) {
		if err := validateLocalConfig(cfg); err != nil {
			return err
		}
	} else {
		if err := validateLabConfig(cfg); err != nil {
			return err
		}
	}
	cond, _ := asMap(cfg["conditions"])
	if err := validateEnvironmentAdmission(cond, "config.conditions.environment_admission"); err != nil {
		return err
	}
	if kindName == "config" {
		if policy, exists := cond["macos_power_policy"]; exists {
			if !validPowerPolicy(policy) {
				return &evidence.ContractError{
					Field:  "config.conditions.macos_power_policy",
					Reason: "inconsistent native policy",
				}
			}
		}
	}
	return nil
}

func validateEnvironmentAdmission(container map[string]any, field string) error {
	if container == nil {
		return nil
	}
	raw, exists := container["environment_admission"]
	if !exists {
		return nil
	}
	adm, ok := asMap(raw)
	if !ok {
		return nil
	}
	fields, ok := stringSlice(adm["required_fields"])
	if !ok {
		return nil
	}
	return checkUniqueStrings(fields, field+".required_fields")
}

func checkUniqueStrings(values []string, field string) error {
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		if _, dup := seen[v]; dup {
			return &evidence.ContractError{Field: field, Reason: "duplicate identifier"}
		}
		seen[v] = struct{}{}
	}
	return nil
}

// validPowerPolicy mirrors contracts/json_digest.py:valid_power_policy (lines 93-107).
func validPowerPolicy(v any) bool {
	m, ok := asMap(v)
	if !ok || !hasExactKeys(m, []string{"source", "ac_online", "low_power_mode", "power_mode", "power_mode_supported"}) {
		return false
	}
	src, ok := m["source"].(string)
	if !ok || !powerPolicySources[src] {
		return false
	}
	if _, ok := m["ac_online"].(bool); !ok {
		return false
	}
	lpm, ok := asInt64(m["low_power_mode"])
	if !ok || !isStrictInt(m["low_power_mode"]) || (lpm != 0 && lpm != 1) {
		return false
	}
	supported, ok := m["power_mode_supported"].(bool)
	if !ok {
		return false
	}
	if supported {
		pm, ok := asInt64(m["power_mode"])
		return ok && isStrictInt(m["power_mode"]) && (pm == 0 || pm == 1 || pm == 2)
	}
	pmStr, ok := m["power_mode"].(string)
	return ok && pmStr == "unsupported"
}
