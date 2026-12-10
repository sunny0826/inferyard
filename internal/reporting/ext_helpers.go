package reporting

import (
	"math"
	"regexp"
	"sort"
)

var (
	extIdentifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	extHex64Re      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func isExtIdentifier(v any) bool {
	s, ok := v.(string)
	return ok && extIdentifierRe.MatchString(s)
}

func isExtHex64(v any) bool {
	s, ok := v.(string)
	return ok && extHex64Re.MatchString(s)
}

func isExtLabel(v any) bool {
	s, ok := v.(string)
	return ok && len(s) > 0
}

func strictNonNegInt(v any) (int64, bool) {
	n, ok := strictInt(v)
	return n, ok && n >= 0
}

func strictPosInt(v any) (int64, bool) {
	n, ok := strictInt(v)
	return n, ok && n >= 1
}

func anySlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, s != nil
	case []map[string]any:
		out := make([]any, len(s))
		for i, m := range s {
			out[i] = m
		}
		return out, true
	case []string:
		out := make([]any, len(s))
		for i, str := range s {
			out[i] = str
		}
		return out, true
	default:
		return nil, false
	}
}

func strictMapSlice(v any) ([]map[string]any, bool) {
	switch s := v.(type) {
	case []map[string]any:
		return s, s != nil
	case []any:
		if s == nil {
			return nil, false
		}
		out := make([]map[string]any, len(s))
		for i, item := range s {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			out[i] = m
		}
		return out, true
	default:
		return nil, false
	}
}

func floatsToAny(vals []float64) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func extFloatMedian(vals []float64) float64 {
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2.0
}

func sortedSetKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func isTruthyVal(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0 && !math.IsNaN(x)
	default:
		if n, ok := strictInt(v); ok {
			return n != 0
		}
		if f, ok := strictFiniteFloat(v); ok {
			return f != 0
		}
		return true
	}
}
