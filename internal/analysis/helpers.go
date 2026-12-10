package analysis

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"inferyard/internal/bundles"
)

// SchemaVersion is the active schema version matching inferyard.SCHEMA_VERSION.
const SchemaVersion = 3

// Power policy sources matching cli/src/inferyard/contracts/json_digest.py.
const (
	PowerPolicySource       = "macos.iokit.power-policy.v1"
	PowerPolicyLegacySource = "macos.pmset.power-policy.v1"
)

// ExecutionStates defines canonical execution states in display order.
var ExecutionStates = []string{"completed", "failed", "invalid", "cancelled", "not_executed"}

// ContractError aliases bundles.ContractError for consistent error handling across packages.
type ContractError = bundles.ContractError

// EvidenceError represents an offline evidence integrity or format failure matching Python EvidenceError.
type EvidenceError struct {
	Code string
}

func (e *EvidenceError) Error() string { return e.Code }

// UnsupportedFormatError matches Python UnsupportedFormat.
type UnsupportedFormatError struct {
	Artifact  string
	Found     any
	Supported []any
}

func (e *UnsupportedFormatError) Error() string {
	return fmt.Sprintf("unsupported %s format: %v", e.Artifact, e.Found)
}

// Rate computes a safe ratio summary matching inferyard.analysis.run_projection.rate.
func Rate(numerator, denominator, excluded int, reason string) map[string]any {
	r := reason
	if r == "" && denominator == 0 {
		r = "zero_denominator"
	}
	var val, reasonOut any
	if r == "" {
		val = float64(numerator) / float64(denominator)
	} else {
		reasonOut = r
	}
	return map[string]any{
		"numerator":   numerator,
		"denominator": denominator,
		"excluded":    excluded,
		"value":       val,
		"reason":      reasonOut,
	}
}

// IsHex reports whether v is a lowercase hexadecimal string of exact length (default 64 if <= 0).
func IsHex(v any, length int) bool {
	if length <= 0 {
		length = 64
	}
	s, ok := v.(string)
	if !ok || len(s) != length {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// IsFinite reports whether v is a strict integer or finite float (booleans rejected).
func IsFinite(v any) bool {
	_, ok := strictFiniteFloat(v)
	return ok
}

// IsNonNegInt reports whether v is a strict non-negative integer (booleans and floats rejected).
func IsNonNegInt(v any, maxVal ...int64) bool {
	n, ok := strictInt(v)
	if !ok || n < 0 {
		return false
	}
	if len(maxVal) > 0 && n > maxVal[0] {
		return false
	}
	return true
}

// ValidPowerPolicy validates a macOS power policy record matching json_digest.valid_power_policy.
func ValidPowerPolicy(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 5 {
		return false
	}
	src, ok := m["source"].(string)
	if !ok || (src != PowerPolicySource && src != PowerPolicyLegacySource) {
		return false
	}
	if _, ok := m["ac_online"].(bool); !ok {
		return false
	}
	lpm, ok := strictInt(m["low_power_mode"])
	if !ok || (lpm != 0 && lpm != 1) {
		return false
	}
	supported, ok := m["power_mode_supported"].(bool)
	if !ok {
		return false
	}
	if supported {
		pm, ok := strictInt(m["power_mode"])
		return ok && (pm == 0 || pm == 1 || pm == 2)
	}
	pmStr, ok := m["power_mode"].(string)
	return ok && pmStr == "unsupported"
}

func strictInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			return 0, false
		}
		bi, ok := new(big.Int).SetString(s, 10)
		if !ok || !bi.IsInt64() {
			return 0, false
		}
		return bi.Int64(), true
	default:
		return 0, false
	}
}

func strictFiniteFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func normalizeScalar(v any) any {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case float32:
		return float64(n)
	case json.Number:
		s := string(n)
		if !strings.ContainsAny(s, ".eE") {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return i
			}
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
		return n
	default:
		return v
	}
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asMapSlice(v any) []map[string]any {
	switch s := v.(type) {
	case []map[string]any:
		return s
	case []any:
		out := make([]map[string]any, 0, len(s))
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func isTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	case []map[string]any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

func strOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func intPtr(v int) *int       { return &v }
func boolPtr(v bool) *bool    { return &v }
func floatPtr(v float64) *float64 { return &v }

func dedupeStrings(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, s := range items {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func nonNilEvidence(refs []map[string]any) []map[string]any {
	if refs == nil {
		return []map[string]any{}
	}
	return refs
}
