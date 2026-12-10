package canonicaljson

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Options controls canonical JSON serialization semantics matching Python json.dumps.
type Options struct {
	// TrailingNewline appends '\n' (true for json_bytes/messages_sha256, false for bundle content_hash).
	TrailingNewline bool
	// SpacedSeparators uses ", " and ": " instead of "," and ":" (matching scoring _display).
	SpacedSeparators bool
}

// Marshal encodes v using compact canonical JSON (separators=(",", ":"), sort_keys=True, ensure_ascii=False).
func Marshal(v any, opts Options) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeValue(&buf, v, opts); err != nil {
		return nil, err
	}
	if opts.TrailingNewline {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// MarshalCompact encodes v with compact separators and trailing LF (Python json_bytes).
func MarshalCompact(v any) ([]byte, error) {
	return Marshal(v, Options{TrailingNewline: true})
}

// MarshalDisplay encodes v with Python default json.dumps separators (", ", ": ") and no trailing LF.
func MarshalDisplay(v any) (string, error) {
	b, err := Marshal(v, Options{SpacedSeparators: true})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Digest returns lowercase SHA-256 hex over compact canonical JSON of v.
func Digest(v any, trailingNewline bool) (string, error) {
	b, err := Marshal(v, Options{TrailingNewline: trailingNewline})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func writeValue(buf *bytes.Buffer, v any, opts Options) error {
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case bool:
		if val {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case string:
		writeJSONString(buf, val)
		return nil
	case json.Number:
		return writeJSONNumber(buf, val)
	case int:
		buf.WriteString(strconv.FormatInt(int64(val), 10))
		return nil
	case int64:
		buf.WriteString(strconv.FormatInt(val, 10))
		return nil
	case int32:
		buf.WriteString(strconv.FormatInt(int64(val), 10))
		return nil
	case uint64:
		buf.WriteString(strconv.FormatUint(val, 10))
		return nil
	case *big.Int:
		if val == nil {
			buf.WriteString("null")
			return nil
		}
		buf.WriteString(val.String())
		return nil
	case float64:
		return writePythonFloat(buf, val)
	case float32:
		return writePythonFloat(buf, float64(val))
	case []any:
		return writeSlice(buf, val, opts)
	case []string:
		return writeStringSlice(buf, val, opts)
	case []map[string]any:
		return writeMapSlice(buf, val, opts)
	case map[string]any:
		return writeObject(buf, val, opts)
	default:
		return marshalViaStrictRoundtrip(buf, v, opts)
	}
}

func marshalViaStrictRoundtrip(buf *bytes.Buffer, v any, opts Options) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	parsed, err := ParseStrict(raw)
	if err != nil {
		return err
	}
	return writeValue(buf, parsed, opts)
}

func writeSlice(buf *bytes.Buffer, items []any, opts Options) error {
	if items == nil {
		buf.WriteString("null")
		return nil
	}
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			writeItemSep(buf, opts)
		}
		if err := writeValue(buf, item, opts); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

func writeStringSlice(buf *bytes.Buffer, items []string, opts Options) error {
	if items == nil {
		buf.WriteString("null")
		return nil
	}
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			writeItemSep(buf, opts)
		}
		writeJSONString(buf, item)
	}
	buf.WriteByte(']')
	return nil
}

func writeMapSlice(buf *bytes.Buffer, items []map[string]any, opts Options) error {
	if items == nil {
		buf.WriteString("null")
		return nil
	}
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			writeItemSep(buf, opts)
		}
		if err := writeObject(buf, item, opts); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

func writeObject(buf *bytes.Buffer, obj map[string]any, opts Options) error {
	if obj == nil {
		buf.WriteString("null")
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			writeItemSep(buf, opts)
		}
		writeJSONString(buf, k)
		writeKeySep(buf, opts)
		if err := writeValue(buf, obj[k], opts); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func writeItemSep(buf *bytes.Buffer, opts Options) {
	if opts.SpacedSeparators {
		buf.WriteString(", ")
	} else {
		buf.WriteByte(',')
	}
}

func writeKeySep(buf *bytes.Buffer, opts Options) {
	if opts.SpacedSeparators {
		buf.WriteString(": ")
	} else {
		buf.WriteByte(':')
	}
}

func writeJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r >= 0 && r < 0x20 {
				_, _ = fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

func writeJSONNumber(buf *bytes.Buffer, n json.Number) error {
	raw := strings.TrimSpace(string(n))
	if raw == "" {
		return errors.New("empty json number")
	}
	if strings.ContainsAny(raw, ".eE") {
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("invalid json float %q: %w", raw, err)
		}
		return writePythonFloat(buf, f)
	}
	bi, ok := new(big.Int).SetString(raw, 10)
	if !ok {
		return fmt.Errorf("invalid json integer %q", raw)
	}
	buf.WriteString(bi.String())
	return nil
}

// writePythonFloat formats f matching CPython's PyOS_double_to_string / json.dumps repr(float).
func writePythonFloat(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return errors.New("non-finite float is not allowed in canonical JSON")
	}
	if f == 0 {
		if math.Signbit(f) {
			buf.WriteString("-0.0")
		} else {
			buf.WriteString("0.0")
		}
		return nil
	}
	neg := math.Signbit(f)
	absF := math.Abs(f)
	// Shortest round-trip scientific form: d[.ddd]e±dd
	sci := strconv.FormatFloat(absF, 'e', -1, 64)
	mantissa, expStr, ok := strings.Cut(sci, "e")
	if !ok {
		return fmt.Errorf("unexpected float representation %q", sci)
	}
	exp, err := strconv.Atoi(expStr)
	if err != nil {
		return err
	}
	if neg {
		buf.WriteByte('-')
	}
	if exp < -4 || exp >= 16 {
		buf.WriteString(mantissa)
		buf.WriteByte('e')
		buf.WriteString(expStr)
		return nil
	}
	digits := strings.ReplaceAll(mantissa, ".", "")
	writeFixedPythonFloat(buf, digits, exp)
	return nil
}

func writeFixedPythonFloat(buf *bytes.Buffer, digits string, exp int) {
	if exp < 0 {
		buf.WriteString("0.")
		for i := 0; i < -exp-1; i++ {
			buf.WriteByte('0')
		}
		buf.WriteString(digits)
		return
	}
	intLen := exp + 1
	if intLen >= len(digits) {
		buf.WriteString(digits)
		for i := len(digits); i < intLen; i++ {
			buf.WriteByte('0')
		}
		buf.WriteString(".0")
		return
	}
	buf.WriteString(digits[:intLen])
	buf.WriteByte('.')
	buf.WriteString(digits[intLen:])
}
