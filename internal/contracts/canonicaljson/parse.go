package canonicaljson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ParseStrict decodes JSON rejecting duplicate object keys, trailing tokens,
// and non-finite numbers, while preserving json.Number int/float distinction.
func ParseStrict(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := parseStrictValue(dec, 0)
	if err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing data in JSON")
	}
	return val, nil
}

func parseStrictValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, errors.New("json nesting limit exceeded")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil
	}
	switch delim {
	case '{':
		return parseStrictObject(dec, depth+1)
	case '[':
		return parseStrictArray(dec, depth+1)
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func parseStrictObject(dec *json.Decoder, depth int) (map[string]any, error) {
	obj := map[string]any{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected string key in JSON object, got %T", keyTok)
		}
		if _, exists := obj[key]; exists {
			return nil, fmt.Errorf("duplicate JSON object key %q", key)
		}
		val, err := parseStrictValue(dec, depth)
		if err != nil {
			return nil, err
		}
		obj[key] = val
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return nil, fmt.Errorf("expected closing '}', got %v", endTok)
	}
	return obj, nil
}

func parseStrictArray(dec *json.Decoder, depth int) ([]any, error) {
	items := []any{}
	for dec.More() {
		val, err := parseStrictValue(dec, depth)
		if err != nil {
			return nil, err
		}
		items = append(items, val)
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := endTok.(json.Delim); !ok || d != ']' {
		return nil, fmt.Errorf("expected closing ']', got %v", endTok)
	}
	return items, nil
}
