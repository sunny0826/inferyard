package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"inferyard/internal/evidence"
)

// checkStrictTypes walks value alongside a JSON Schema node to enforce Python's
// strict int-vs-float distinction, finite numbers, and rejection of non-JSON types
// (such as time.Time decoded from TOML).
func checkStrictTypes(val any, node, defs map[string]any, loc string) error {
	if err := rejectNonJSONValue(val, loc); err != nil {
		return err
	}
	if node == nil {
		return nil
	}
	node = resolveSchemaRef(node, defs)
	if node == nil {
		return nil
	}
	if err := checkNodeStrictType(val, node, loc); err != nil {
		return err
	}
	if alts, ok := node["anyOf"].([]any); ok && len(alts) > 0 {
		return checkUnionStrictTypes(val, alts, defs, loc)
	}
	if alts, ok := node["oneOf"].([]any); ok && len(alts) > 0 {
		return checkUnionStrictTypes(val, alts, defs, loc)
	}
	switch v := val.(type) {
	case map[string]any:
		props, _ := node["properties"].(map[string]any)
		addProps, _ := node["additionalProperties"].(map[string]any)
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			childLoc := fieldPath(loc, k)
			if childNode, ok := props[k].(map[string]any); ok {
				if err := checkStrictTypes(v[k], childNode, defs, childLoc); err != nil {
					return err
				}
			} else if addProps != nil {
				if err := checkStrictTypes(v[k], addProps, defs, childLoc); err != nil {
					return err
				}
			} else if err := rejectNonJSONValue(v[k], childLoc); err != nil {
				return err
			}
		}
	case []any:
		itemNode, _ := node["items"].(map[string]any)
		for i, item := range v {
			childLoc := fmt.Sprintf("%s[%d]", loc, i)
			if err := checkStrictTypes(item, itemNode, defs, childLoc); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkUnionStrictTypes(val any, alts []any, defs map[string]any, loc string) error {
	if val == nil {
		return nil
	}
	if m, ok := val.(map[string]any); ok {
		if kVal, hasKind := m["kind"].(string); hasKind {
			for _, rawAlt := range alts {
				alt := resolveSchemaRef(mapOrNil(rawAlt), defs)
				if alt == nil {
					continue
				}
				props, _ := alt["properties"].(map[string]any)
				kindProp := resolveSchemaRef(mapOrNil(props["kind"]), defs)
				if kindProp != nil {
					if enumVals, ok := kindProp["enum"].([]any); ok && slices.Contains(enumVals, any(kVal)) {
						return checkStrictTypes(val, alt, defs, loc)
					}
				}
			}
		}
	}
	nonNullCount := 0
	intOnlyCount := 0
	for _, rawAlt := range alts {
		alt := resolveSchemaRef(mapOrNil(rawAlt), defs)
		if alt == nil || alt["type"] == "null" {
			continue
		}
		nonNullCount++
		if err := checkNodeStrictType(val, alt, loc); err != nil {
			intOnlyCount++
		}
	}
	if nonNullCount > 0 && intOnlyCount == nonNullCount {
		return &evidence.ContractError{Field: loc, Reason: "invalid type or non-finite number"}
	}
	if nonNullCount == 1 {
		for _, rawAlt := range alts {
			alt := resolveSchemaRef(mapOrNil(rawAlt), defs)
			if alt != nil && alt["type"] != "null" {
				return checkStrictTypes(val, alt, defs, loc)
			}
		}
	}
	return nil
}

func mapOrNil(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func resolveSchemaRef(node, defs map[string]any) map[string]any {
	const prefix = "#/$defs/"
	for depth := 0; depth < 16 && node != nil; depth++ {
		ref, ok := node["$ref"].(string)
		if !ok || len(ref) <= len(prefix) || ref[:len(prefix)] != prefix {
			return node
		}
		next, _ := defs[ref[len(prefix):]].(map[string]any)
		node = next
	}
	return node
}

func checkNodeStrictType(val any, node map[string]any, loc string) error {
	rawType, hasType := node["type"]
	if !hasType {
		return nil
	}
	var allowed []string
	switch t := rawType.(type) {
	case string:
		allowed = []string{t}
	case []any:
		allowed = toStringSlice(t)
	}
	if len(allowed) == 0 {
		return nil
	}
	hasInt := slices.Contains(allowed, "integer")
	hasNum := slices.Contains(allowed, "number")
	if hasInt && !hasNum {
		if _, isFloat := val.(float64); isFloat {
			return &evidence.ContractError{Field: loc, Reason: "invalid type or non-finite number"}
		}
		if _, isFloat32 := val.(float32); isFloat32 {
			return &evidence.ContractError{Field: loc, Reason: "invalid type or non-finite number"}
		}
	}
	return nil
}

func rejectNonJSONValue(val any, loc string) error {
	switch v := val.(type) {
	case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number, []string:
		return nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return &evidence.ContractError{Field: loc, Reason: "invalid type or non-finite number"}
		}
		return nil
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return &evidence.ContractError{Field: loc, Reason: "invalid type or non-finite number"}
		}
		return nil
	case []any:
		for i, item := range v {
			if err := rejectNonJSONValue(item, fmt.Sprintf("%s[%d]", loc, i)); err != nil {
				return err
			}
		}
		return nil
	case []map[string]any:
		for i, item := range v {
			if err := rejectNonJSONValue(item, fmt.Sprintf("%s[%d]", loc, i)); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for k, item := range v {
			if err := rejectNonJSONValue(item, fieldPath(loc, k)); err != nil {
				return err
			}
		}
		return nil
	default:
		return &evidence.ContractError{Field: loc, Reason: "invalid type or non-finite number"}
	}
}

func schemaErrorToContract(err error, root string) *evidence.ContractError {
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return &evidence.ContractError{Field: root, Reason: "schema validation failed"}
	}
	leaf := deepestValidationError(verr)
	field := formatInstanceLocation(root, leaf.InstanceLocation)
	switch k := leaf.ErrorKind.(type) {
	case *kind.Required:
		if len(k.Missing) > 0 {
			missing := append([]string(nil), k.Missing...)
			sort.Strings(missing)
			field = fieldPath(field, missing[0])
		}
		return &evidence.ContractError{Field: field, Reason: "required field missing"}
	case *kind.AdditionalProperties:
		if len(k.Properties) > 0 {
			props := append([]string(nil), k.Properties...)
			sort.Strings(props)
			field = fieldPath(field, props[0])
		}
		return &evidence.ContractError{Field: field, Reason: "unknown field"}
	case *kind.Type:
		return &evidence.ContractError{Field: field, Reason: "invalid type or non-finite number"}
	case *kind.Const:
		return &evidence.ContractError{Field: field, Reason: "must equal the fixed contract value"}
	case *kind.Enum:
		return &evidence.ContractError{Field: field, Reason: "unsupported enum value"}
	case *kind.Minimum:
		return &evidence.ContractError{Field: field, Reason: "violates minimum"}
	case *kind.Maximum:
		return &evidence.ContractError{Field: field, Reason: "violates maximum"}
	case *kind.ExclusiveMinimum:
		return &evidence.ContractError{Field: field, Reason: "violates exclusiveMinimum"}
	case *kind.ExclusiveMaximum:
		return &evidence.ContractError{Field: field, Reason: "violates exclusiveMaximum"}
	case *kind.MinLength:
		return &evidence.ContractError{Field: field, Reason: "must not be empty"}
	case *kind.MaxLength:
		return &evidence.ContractError{Field: field, Reason: "string exceeds maximum length"}
	case *kind.Pattern:
		return &evidence.ContractError{Field: field, Reason: "invalid format"}
	case *kind.MinItems:
		return &evidence.ContractError{Field: field, Reason: "too few items"}
	case *kind.MaxItems:
		return &evidence.ContractError{Field: field, Reason: "too many items"}
	case *kind.MinProperties:
		return &evidence.ContractError{Field: field, Reason: "too few fields"}
	case *kind.OneOf, *kind.AnyOf:
		return &evidence.ContractError{Field: field, Reason: "does not match the allowed types or variants"}
	default:
		return &evidence.ContractError{Field: field, Reason: "schema validation failed"}
	}
}

func deepestValidationError(v *jsonschema.ValidationError) *jsonschema.ValidationError {
	cur := v
	for len(cur.Causes) > 0 {
		next := cur.Causes[0]
		for _, c := range cur.Causes {
			if len(c.InstanceLocation) > len(next.InstanceLocation) {
				next = c
			}
		}
		cur = next
	}
	return cur
}

func formatInstanceLocation(root string, loc []string) string {
	out := root
	for _, seg := range loc {
		if arrayIndexRe.MatchString(seg) {
			out += "[" + seg + "]"
		} else {
			out = fieldPath(out, seg)
		}
	}
	return out
}

func fieldPath(prefix, key string) string {
	if fieldNameRe.MatchString(key) {
		return prefix + "." + key
	}
	return prefix + ".<unknown-field>"
}
