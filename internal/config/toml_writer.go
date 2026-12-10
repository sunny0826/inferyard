package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"inferyard/internal/contracts/canonicaljson"
)

const (
	// DefaultTOMLComment matches cli/src/inferyard/config/toml_writer.py's default header comment.
	DefaultTOMLComment = "Unbound candidate; bind an externally started service."
	// BoundTOMLComment matches cli/src/inferyard/config/service_binding.py's bound header comment.
	BoundTOMLComment = "Bound to an external service; run performs current probes."
)

// RenderTOML deterministically renders doc to valid TOML matching toml_writer.py with round-trip verification.
func RenderTOML(doc map[string]any) (string, error) {
	return RenderTOMLWithComment(doc, DefaultTOMLComment)
}

// RenderTOMLWithComment renders doc with an explicit header comment and verifies round-trip equivalence.
func RenderTOMLWithComment(doc map[string]any, comment string) (string, error) {
	if !isValidTOMLComment(comment) {
		return "", errors.New("invalid TOML header comment")
	}
	norm, err := normalizeTypedMap(doc, "$")
	if err != nil {
		return "", err
	}
	lines := []string{"# " + comment}
	skipSV := false
	if sv, ok := norm["schema_version"]; ok {
		if _, isTbl := sv.(map[string]any); !isTbl {
			lines = append(lines, "schema_version = "+formatTOMLValue(sv))
			skipSV = true
		}
	}
	appendTOMLBody(&lines, nil, norm, skipSV)
	rendered := strings.Join(lines, "\n") + "\n"
	if err := verifyTOMLRoundTripNormalized(rendered, norm); err != nil {
		return "", fmt.Errorf("configuration serialization mismatch: %w", err)
	}
	return rendered, nil
}

// VerifyTOMLRoundTrip parses rendered TOML via BurntSushi/toml and verifies semantic equality against expected.
func VerifyTOMLRoundTrip(rendered string, expected map[string]any) error {
	norm, err := normalizeTypedMap(expected, "$")
	if err != nil {
		return err
	}
	return verifyTOMLRoundTripNormalized(rendered, norm)
}

// WriteVerifiedTOML renders, round-trip verifies, and atomically writes doc without following symlinks or overwriting.
func WriteVerifiedTOML(path string, doc map[string]any) error {
	return WriteVerifiedTOMLWithComment(path, doc, DefaultTOMLComment)
}

// WriteVerifiedTOMLWithComment renders with comment, round-trip verifies, and atomically publishes path exclusively.
func WriteVerifiedTOMLWithComment(path string, doc map[string]any, comment string) error {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return errors.New("invalid TOML output path")
	}
	rendered, err := RenderTOMLWithComment(doc, comment)
	if err != nil {
		return err
	}
	return writeFileAtomicExclusive(path, []byte(rendered))
}

func verifyTOMLRoundTripNormalized(rendered string, expected map[string]any) error {
	if !utf8.ValidString(rendered) {
		return errors.New("rendered TOML is not valid UTF-8")
	}
	var decoded map[string]any
	if _, err := toml.Decode(rendered, &decoded); err != nil {
		return fmt.Errorf("decode rendered TOML: %w", err)
	}
	if decoded == nil {
		decoded = map[string]any{}
	}
	return verifyTOMLMapEqual(normalizeTOMLValue(decoded).(map[string]any), expected, "$")
}

func appendTOMLBody(lines *[]string, path []string, values map[string]any, skipSchemaVersion bool) {
	if len(path) > 0 {
		parts := make([]string, len(path))
		for i, seg := range path {
			parts[i] = formatTOMLKey(seg)
		}
		*lines = append(*lines, "", "["+strings.Join(parts, ".")+"]")
	}
	keys := sortedKeys(values)
	for _, k := range keys {
		if skipSchemaVersion && k == "schema_version" {
			continue
		}
		if _, isTbl := values[k].(map[string]any); !isTbl {
			*lines = append(*lines, formatTOMLKey(k)+" = "+formatTOMLValue(values[k]))
		}
	}
	for _, k := range keys {
		if sub, isTbl := values[k].(map[string]any); isTbl {
			appendTOMLBody(lines, append(append([]string(nil), path...), k), sub, false)
		}
	}
}

func formatTOMLValue(val any) string {
	switch v := val.(type) {
	case map[string]any:
		keys := sortedKeys(v)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = formatTOMLKey(k) + " = " + formatTOMLValue(v[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = formatTOMLValue(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		raw, _ := canonicaljson.Marshal(v, canonicaljson.Options{})
		return string(raw)
	case bool:
		return strconv.FormatBool(v)
	case string:
		return quoteTOMLString(v)
	default:
		panic(fmt.Sprintf("unexpected normalized TOML value %T", val))
	}
}

func formatTOMLKey(key string) string {
	if key == "" {
		return `""`
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return quoteTOMLString(key)
		}
	}
	return key
}

func isValidTOMLComment(comment string) bool {
	if !utf8.ValidString(comment) {
		return false
	}
	for _, r := range comment {
		if r == 0x7f || (r < 0x20 && r != '\t') {
			return false
		}
	}
	return true
}

var tomlEscapes = map[rune]string{
	'"': `\"`, '\\': `\\`, '\b': `\b`, '\f': `\f`,
	'\n': `\n`, '\r': `\r`, '\t': `\t`, 0x7f: `\u007f`,
}

func quoteTOMLString(s string) string {
	var buf strings.Builder
	buf.Grow(len(s) + 2)
	buf.WriteByte('"')
	for _, r := range s {
		if esc, ok := tomlEscapes[r]; ok {
			buf.WriteString(esc)
		} else if r >= 0 && r < 0x20 {
			_, _ = fmt.Fprintf(&buf, `\u%04x`, r)
		} else {
			buf.WriteRune(r)
		}
	}
	buf.WriteByte('"')
	return buf.String()
}

func normalizeTOMLInput(v any, loc string) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, fmt.Errorf("%s: nil value is not supported in TOML", loc)
	case bool:
		return x, nil
	case string:
		if !utf8.ValidString(x) {
			return nil, fmt.Errorf("%s: invalid UTF-8 string", loc)
		}
		return x, nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, *big.Int:
		if bi, isBig := x.(*big.Int); isBig && bi == nil {
			return nil, fmt.Errorf("%s: nil integer is not supported in TOML", loc)
		}
		iv, ok := asInt64(x)
		if !ok {
			return nil, fmt.Errorf("%s: integer exceeds TOML int64 range", loc)
		}
		return iv, nil
	case float64, float32:
		f, ok := asFloat64(x)
		if !ok {
			return nil, fmt.Errorf("%s: non-finite float is not supported in TOML", loc)
		}
		return f, nil
	case json.Number:
		return normalizeTOMLJSONNumber(x, loc)
	case map[string]any:
		return normalizeTypedMap(x, loc)
	case map[string]string:
		return normalizeTypedMap(x, loc)
	case []any:
		return normalizeTypedSlice(x, loc)
	case []string:
		return normalizeTypedSlice(x, loc)
	case []map[string]any:
		return normalizeTypedSlice(x, loc)
	case []int:
		return normalizeTypedSlice(x, loc)
	case []int64:
		return normalizeTypedSlice(x, loc)
	case []float64:
		return normalizeTypedSlice(x, loc)
	case []bool:
		return normalizeTypedSlice(x, loc)
	default:
		return nil, fmt.Errorf("%s: unsupported TOML value type %T", loc, v)
	}
}

func normalizeTOMLJSONNumber(n json.Number, loc string) (any, error) {
	raw := strings.TrimSpace(string(n))
	if strings.ContainsAny(raw, ".eE") {
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%s: invalid or non-finite float %q", loc, raw)
		}
		return f, nil
	}
	iv, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid TOML integer %q: %w", loc, raw, err)
	}
	return iv, nil
}

func normalizeTypedMap[V any](m map[string]V, loc string) (map[string]any, error) {
	if m == nil {
		return nil, fmt.Errorf("%s: nil map is not supported in TOML", loc)
	}
	out := make(map[string]any, len(m))
	for _, k := range sortedKeys(m) {
		if !utf8.ValidString(k) {
			return nil, fmt.Errorf("%s: invalid UTF-8 key", loc)
		}
		v, err := normalizeTOMLInput(m[k], loc+"."+k)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

func normalizeTypedSlice[T any](s []T, loc string) ([]any, error) {
	if s == nil {
		return nil, fmt.Errorf("%s: nil slice is not supported in TOML", loc)
	}
	out := make([]any, len(s))
	for i, item := range s {
		v, err := normalizeTOMLInput(item, fmt.Sprintf("%s[%d]", loc, i))
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func verifyTOMLMapEqual(actual, expected map[string]any, loc string) error {
	for _, k := range sortedKeys(expected) {
		actVal, ok := actual[k]
		if !ok {
			return fmt.Errorf("%s.%s: missing in rendered TOML", loc, k)
		}
		if err := verifyTOMLValueEqual(actVal, expected[k], loc+"."+k); err != nil {
			return err
		}
	}
	for _, k := range sortedKeys(actual) {
		if _, ok := expected[k]; !ok {
			return fmt.Errorf("%s.%s: unexpected key in rendered TOML", loc, k)
		}
	}
	return nil
}

func verifyTOMLValueEqual(actual, expected any, loc string) error {
	switch exp := expected.(type) {
	case map[string]any:
		act, ok := actual.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: got %T, want table", loc, actual)
		}
		return verifyTOMLMapEqual(act, exp, loc)
	case []any:
		act, ok := actual.([]any)
		if !ok || len(act) != len(exp) {
			return fmt.Errorf("%s: array mismatch: got %#v, want len %d", loc, actual, len(exp))
		}
		for i := range exp {
			if err := verifyTOMLValueEqual(act[i], exp[i], fmt.Sprintf("%s[%d]", loc, i)); err != nil {
				return err
			}
		}
		return nil
	default:
		// Interface equality enforces identical dynamic type (int64 vs float64 vs bool vs string)
		// and exact value equality; non-finite actual floats never equal normalized finite expected values.
		if actual != exp {
			return fmt.Errorf("%s: mismatch: got %#v (%T), want %#v (%T)", loc, actual, actual, exp, exp)
		}
		return nil
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func writeFileAtomicExclusive(path string, data []byte) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write TOML to symlink %q: %w", path, os.ErrExist)
		}
		return fmt.Errorf("refusing to overwrite existing path %q: %w", path, os.ErrExist)
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(path)
	if dirInfo, err := os.Stat(dir); err != nil {
		return err
	} else if !dirInfo.IsDir() {
		return fmt.Errorf("parent path %q is not a directory", dir)
	}
	tmp, err := os.CreateTemp(dir, ".toml-*.tmp")
	if err != nil {
		return err
	}
	tmpPath, cleanup := tmp.Name(), true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cErr := tmp.Close(); err == nil {
		err = cErr
	}
	if err != nil {
		return err
	}
	if err := publishExclusive(tmpPath, path, dir); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func publishExclusive(tmpPath, path, dir string) error {
	renameSafe := func() error {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("refusing to overwrite %q: %w", path, os.ErrExist)
		}
		return os.Rename(tmpPath, path)
	}
	if runtime.GOOS == "windows" {
		return renameSafe()
	}
	if err := os.Link(tmpPath, path); err == nil {
		_ = os.Remove(tmpPath)
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("refusing to overwrite %q: %w", path, os.ErrExist)
	} else if err := renameSafe(); err != nil {
		return err
	}
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}
