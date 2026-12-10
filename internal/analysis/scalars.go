package analysis

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func pythonMedian(values []any) any {
	if len(values) == 0 {
		return nil
	}
	norm := make([]any, len(values))
	for i, v := range values {
		norm[i] = normalizeScalar(v)
	}
	slices.SortStableFunc(norm, compareNumeric)
	mid := len(norm) / 2
	if len(norm)%2 == 1 {
		return norm[mid]
	}
	a, _ := strictFiniteFloat(norm[mid-1])
	b, _ := strictFiniteFloat(norm[mid])
	return (a + b) / 2.0
}

func compareNumeric(a, b any) int {
	fa, _ := strictFiniteFloat(a)
	fb, _ := strictFiniteFloat(b)
	switch {
	case fa < fb:
		return -1
	case fa > fb:
		return 1
	default:
		return 0
	}
}

func subScalar(a, b any) any {
	ia, okA := strictInt(a)
	ib, okB := strictInt(b)
	if okA && okB {
		return ia - ib
	}
	fa, _ := strictFiniteFloat(a)
	fb, _ := strictFiniteFloat(b)
	return fa - fb
}

func mulScalar(a, b any) any {
	ia, okA := strictInt(a)
	ib, okB := strictInt(b)
	if okA && okB {
		return ia * ib
	}
	fa, _ := strictFiniteFloat(a)
	fb, _ := strictFiniteFloat(b)
	return fa * fb
}

func extremumScalar(values []any, wantMax bool) any {
	if len(values) == 0 {
		return nil
	}
	best := normalizeScalar(values[0])
	bestF, _ := strictFiniteFloat(best)
	for _, raw := range values[1:] {
		cur := normalizeScalar(raw)
		curF, _ := strictFiniteFloat(cur)
		if (wantMax && curF > bestF) || (!wantMax && curF < bestF) {
			best = cur
			bestF = curF
		}
	}
	return best
}

func deepEqualJSON(a, b any) bool {
	na := normalizeScalar(a)
	nb := normalizeScalar(b)
	if na == nil || nb == nil {
		return na == nil && nb == nil
	}
	switch va := na.(type) {
	case bool:
		vb, ok := nb.(bool)
		return ok && va == vb
	case string:
		vb, ok := nb.(string)
		return ok && va == vb
	case int64:
		switch vb := nb.(type) {
		case int64:
			return va == vb
		case float64:
			return float64(va) == vb
		default:
			return false
		}
	case float64:
		switch vb := nb.(type) {
		case float64:
			return va == vb
		case int64:
			return va == float64(vb)
		default:
			return false
		}
	case map[string]any:
		vb, ok := nb.(map[string]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for k, av := range va {
			bv, exists := vb[k]
			if !exists || !deepEqualJSON(av, bv) {
				return false
			}
		}
		return true
	default:
		sa, okA := toAnySlice(na)
		sb, okB := toAnySlice(nb)
		if !okA || !okB || len(sa) != len(sb) {
			return false
		}
		for i := range sa {
			if !deepEqualJSON(sa[i], sb[i]) {
				return false
			}
		}
		return true
	}
}

func toAnySlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, true
	case []string:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, true
	case []map[string]any:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, true
	case []int:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = int64(x)
		}
		return out, true
	case []int64:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, true
	default:
		return nil, false
	}
}

func pythonValueRepr(v any) string {
	switch x := normalizeScalar(v).(type) {
	case nil:
		return "None"
	case int64:
		return strconv.FormatInt(x, 10)
	case string:
		if strings.Contains(x, "'") && !strings.Contains(x, `"`) {
			escaped := strings.ReplaceAll(x, `\`, `\\`)
			return `"` + escaped + `"`
		}
		escaped := strings.ReplaceAll(x, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `'`, `\'`)
		return "'" + escaped + "'"
	case []string:
		parts := make([]string, len(x))
		for i, s := range x {
			parts[i] = pythonValueRepr(s)
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	default:
		return fmt.Sprint(x)
	}
}

func pythonTupleRepr(elems ...any) string {
	parts := make([]string, len(elems))
	for i, e := range elems {
		parts[i] = pythonValueRepr(e)
	}
	if len(parts) == 1 {
		return "(" + parts[0] + ",)"
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func pythonStr(v any) string {
	if v == nil {
		return "None"
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(normalizeScalar(v))
}
