package reporting

import (
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

var publicStartupBindings = map[string]string{
	"-m":                   "model",
	"--model":              "model",
	"--chat-template-file": "template",
	"--host":               "host",
	"--port":               "port",
}

func publicNumber(value any) (any, error) {
	if value != nil && !analysis.IsFinite(value) {
		return nil, evidence.NewEvidenceError("invalid_public_numeric_field")
	}
	return value, nil
}

func publicDigest(value any) (string, error) {
	if !analysis.IsHex(value, 64) {
		return "", evidence.NewEvidenceError("invalid_public_identity_hash")
	}
	return value.(string), nil
}

func strictPublicBool(value any) (bool, error) {
	b, ok := value.(bool)
	if !ok {
		return false, evidence.NewEvidenceError("invalid_public_boolean_field")
	}
	return b, nil
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isEmptyJSONList(v any) bool {
	switch s := v.(type) {
	case []any:
		return s != nil && len(s) == 0
	case []string:
		return s != nil && len(s) == 0
	default:
		return false
	}
}

func publicStringSlice(v any) ([]string, bool) {
	switch s := v.(type) {
	case []string:
		if s == nil {
			return nil, false
		}
		return append([]string(nil), s...), true
	case []any:
		if s == nil {
			return nil, false
		}
		out := make([]string, len(s))
		for i, item := range s {
			str, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = str
		}
		return out, true
	default:
		return nil, false
	}
}

func publicNumericFields(record map[string]any, names ...string) (map[string]any, error) {
	out := make(map[string]any, len(names))
	for _, k := range names {
		v, exists := record[k]
		if !exists {
			continue
		}
		nv, err := publicNumber(v)
		if err != nil {
			return nil, err
		}
		out[k] = nv
	}
	return out, nil
}

// portableStartup mirrors cli/src/inferyard/config/public_recipe.py:portable_startup.
func portableStartup(cfg map[string]any) (map[string]any, error) {
	engine := asMap(cfg["engine"])
	model := asMap(cfg["model"])
	args, ok := publicStringSlice(engine["startup_args"])
	if !ok {
		return nil, evidence.NewEvidenceError("invalid_startup_binding")
	}
	normalized := make([]string, 0, len(args))
	seen := make(map[string]bool)
	for index := 0; index < len(args); index++ {
		argument := args[index]
		flag, inline, hasSep := strings.Cut(argument, "=")
		binding, isBinding := publicStartupBindings[flag]
		if !isBinding {
			normalized = append(normalized, argument)
			continue
		}
		if seen[binding] {
			return nil, evidence.NewEvidenceError("duplicate_startup_binding")
		}
		seen[binding] = true
		var value string
		if hasSep {
			value = inline
		} else {
			index++
			if index >= len(args) {
				return nil, evidence.NewEvidenceError("missing_startup_binding")
			}
			value = args[index]
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return nil, evidence.NewEvidenceError("invalid_startup_binding")
		}
		if err := validateStartupBindingValue(binding, value, model); err != nil {
			return nil, err
		}
		normalized = append(normalized, "binding:"+binding, "<local>")
	}
	if !seen["model"] {
		return nil, evidence.NewEvidenceError("missing_startup_model_binding")
	}
	replaceable := make([]string, 0, len(seen))
	for b := range seen {
		replaceable = append(replaceable, b)
	}
	sort.Strings(replaceable)
	sha, err := canonicalDigest(normalized)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"normalization":         "local-bindings.v1",
		"sha256":                sha,
		"replaceable_bindings":  replaceable,
		"artifact_bytes_verified": false,
	}, nil
}

func validateStartupBindingValue(binding, value string, model map[string]any) error {
	switch binding {
	case "model", "template":
		key := "local_path"
		if binding == "template" {
			key = "template_path"
		}
		expectedRaw, ok := model[key].(string)
		if !ok || expectedRaw == "" {
			return evidence.NewEvidenceError("startup_artifact_binding_mismatch")
		}
		resolvedVal, err1 := evidence.ResolvePath(value)
		resolvedExp, err2 := evidence.ResolvePath(expectedRaw)
		if err1 != nil || err2 != nil || resolvedVal != resolvedExp {
			return evidence.NewEvidenceError("startup_artifact_binding_mismatch")
		}
	case "host":
		if value != "localhost" {
			addr, err := netip.ParseAddr(value)
			if err != nil || !addr.IsLoopback() {
				return evidence.NewEvidenceError("startup_host_not_loopback")
			}
		}
	case "port":
		if !isASCIIDigits(value) {
			return evidence.NewEvidenceError("invalid_startup_port")
		}
		port, err := strconv.Atoi(value)
		if err != nil || port <= 0 || port >= 65536 {
			return evidence.NewEvidenceError("invalid_startup_port")
		}
	}
	return nil
}
