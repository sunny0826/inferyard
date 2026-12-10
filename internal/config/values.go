package config

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	hex64Re        = regexp.MustCompile(`^[a-f0-9]{64}$`)
	identifierRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	fieldNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	arrayIndexRe   = regexp.MustCompile(`^(?:0|[1-9][0-9]*)$`)
	winDriveAbsRe  = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	winUNCAbsRe    = regexp.MustCompile(`^(?:\\\\|//)[^\\/]+[\\/][^\\/]+`)
	stateDirEnvVar = "INFERYARD_NODE_STATE_DIR"
)

func isStrictInt(v any) bool {
	switch n := v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case *big.Int:
		return n != nil
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			return false
		}
		_, ok := new(big.Int).SetString(s, 10)
		return ok
	default:
		return false
	}
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		if uint64(n) > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case *big.Int:
		if n == nil || !n.IsInt64() {
			return 0, false
		}
		return n.Int64(), true
	case json.Number:
		if strings.ContainsAny(string(n), ".eE") {
			return 0, false
		}
		i, err := strconv.ParseInt(string(n), 10, 64)
		return i, err == nil
	default:
		return 0, false
	}
}

func asFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func isFiniteNumber(v any) bool {
	_, ok := asFloat64(v)
	return ok
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok && m != nil
}

func asSlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, s != nil
	case []string:
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out, true
	case []map[string]any:
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}

func stringSlice(v any) ([]string, bool) {
	if ss, ok := v.([]string); ok && ss != nil {
		return append([]string(nil), ss...), true
	}
	sl, ok := v.([]any)
	if !ok || sl == nil {
		return nil, false
	}
	out := make([]string, len(sl))
	for i, item := range sl {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

func isHex64(v any) bool {
	s, ok := v.(string)
	return ok && hex64Re.MatchString(s)
}

func hasExactKeys(m map[string]any, keys []string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func deepCopyValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return deepCopyMap(val)
	case []any:
		if val == nil {
			return nil
		}
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = deepCopyValue(item)
		}
		return out
	case []string:
		if val == nil {
			return nil
		}
		return append([]string(nil), val...)
	case []map[string]any:
		if val == nil {
			return nil
		}
		out := make([]map[string]any, len(val))
		for i, item := range val {
			out[i] = deepCopyMap(item)
		}
		return out
	default:
		return v
	}
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCopyValue(v)
	}
	return out
}

// pyNum preserves Python int vs float semantics during plan budget arithmetic so
// canonical JSON and plan_sha256 match Python byte-for-byte.
type pyNum struct {
	isFloat bool
	i       int64
	f       float64
}

func toPyNum(v any) (pyNum, bool) {
	if iv, ok := asInt64(v); ok {
		return pyNum{isFloat: false, i: iv, f: float64(iv)}, true
	}
	if fv, ok := asFloat64(v); ok {
		return pyNum{isFloat: true, f: fv}, true
	}
	return pyNum{}, false
}

func (n pyNum) toAny() any {
	if n.isFloat {
		return n.f
	}
	return n.i
}

func addPyNum(a, b pyNum) pyNum {
	if !a.isFloat && !b.isFloat {
		s := a.i + b.i
		return pyNum{isFloat: false, i: s, f: float64(s)}
	}
	return pyNum{isFloat: true, f: a.f + b.f}
}

func mulPyNum(a, b pyNum) pyNum {
	if !a.isFloat && !b.isFloat {
		p := a.i * b.i
		return pyNum{isFloat: false, i: p, f: float64(p)}
	}
	return pyNum{isFloat: true, f: a.f * b.f}
}

func mathIsClose(a, b float64) bool {
	if a == b {
		return true
	}
	if math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return false
	}
	return math.Abs(a-b) <= 1e-9*math.Max(math.Abs(a), math.Abs(b))
}

// isWindowsAbsPath matches Python PureWindowsPath(s).is_absolute().
func isWindowsAbsPath(raw string) bool {
	if raw == "" {
		return false
	}
	return winDriveAbsRe.MatchString(raw) || winUNCAbsRe.MatchString(raw)
}

// normalizeWindowsPath matches str(PureWindowsPath(raw)) for equality/casefold checks.
func normalizeWindowsPath(raw string) string {
	s := strings.ReplaceAll(raw, "/", `\`)
	prefix := ""
	rest := s
	if strings.HasPrefix(s, `\\`) {
		trimmed := strings.TrimLeft(s, `\`)
		parts := strings.Split(trimmed, `\`)
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			prefix = `\\` + parts[0] + `\` + parts[1] + `\`
			rest = strings.Join(parts[2:], `\`)
		}
	} else if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && s[2] == '\\' {
		prefix = s[:3]
		rest = s[3:]
	}
	var segs []string
	for _, seg := range strings.Split(rest, `\`) {
		if seg == "" || seg == "." {
			continue
		}
		segs = append(segs, seg)
	}
	if prefix == "" {
		return strings.Join(segs, `\`)
	}
	return prefix + strings.Join(segs, `\`)
}

// parseAbsolutePath mirrors contracts/local_engines.py:parse_absolute_path.
func parseAbsolutePath(raw string) (string, bool, bool) {
	if raw == "" {
		return "", false, false
	}
	if strings.HasPrefix(raw, "/") {
		cleaned := path.Clean(raw)
		if cleaned != raw {
			return "", false, false
		}
		for _, seg := range strings.Split(raw, "/") {
			if seg == ".." {
				return "", false, false
			}
		}
		return cleaned, false, true
	}
	if !isWindowsAbsPath(raw) {
		return "", false, false
	}
	norm := strings.ReplaceAll(raw, "/", `\`)
	for _, seg := range strings.Split(norm, `\`) {
		if seg == ".." {
			return "", true, false
		}
	}
	return strings.ToLower(normalizeWindowsPath(raw)), true, true
}

func isAbsolutePath(raw string) bool {
	_, _, ok := parseAbsolutePath(raw)
	return ok
}

// pathSuffixLower mirrors Python Path(raw).suffix.lower() / PureWindowsPath(raw).suffix.lower().
func pathSuffixLower(raw string, windows bool) string {
	s := raw
	if windows {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	s = strings.TrimRight(s, "/")
	base := path.Base(s)
	if base == "" || base == "." || base == ".." {
		return ""
	}
	idx := strings.LastIndexByte(base, '.')
	if idx <= 0 {
		return ""
	}
	if strings.Trim(base[:idx], ".") == "" {
		return ""
	}
	return strings.ToLower(base[idx:])
}

// resolvePath matches Python Path(p).resolve(): resolves symlinks along the longest
// existing prefix and joins any non-existent trailing path components.
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	var tail []string
	cur := filepath.Clean(abs)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{filepath.Clean(resolved)}, tail...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
	}
}

func resolveFrom(baseDir, raw string) (string, error) {
	target := raw
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseDir, target)
	}
	return resolvePath(target)
}

func isWithinRoot(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func resolveDefaultStateDir() (string, error) {
	if configured := strings.TrimSpace(os.Getenv(stateDirEnvVar)); configured != "" {
		return expandUserPath(configured)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return expandUserPath(filepath.Join(home, ".inferyard", "node"))
}

func expandUserPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home dir: %w", err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve absolute state dir: %w", err)
	}
	return filepath.Clean(abs), nil
}
