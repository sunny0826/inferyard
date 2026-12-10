package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/schemas"
	"inferyard/internal/evidence"
)

type compiledBranch struct {
	schema *jsonschema.Schema
	root   map[string]any
	defs   map[string]any
}

var (
	configSchemasOnce   sync.Once
	configInputBranches [3]compiledBranch
	configFullBranches  [3]compiledBranch
	configSchemasErr    error
)

func loadConfigSchemas() error {
	configSchemasOnce.Do(func() {
		raw, err := schemas.RawBytes("config_input")
		if err != nil {
			configSchemasErr = err
			return
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			configSchemasErr = fmt.Errorf("parse config_input schema: %w", err)
			return
		}
		oneOf, ok := doc["oneOf"].([]any)
		if !ok || len(oneOf) != 3 {
			configSchemasErr = errors.New("config_input schema expected 3 oneOf branches")
			return
		}
		defs, _ := doc["$defs"].(map[string]any)
		schemaMeta, _ := doc["$schema"].(string)

		for i := 0; i < 3; i++ {
			branchMap, ok := oneOf[i].(map[string]any)
			if !ok {
				configSchemasErr = fmt.Errorf("config_input oneOf[%d] is not an object", i)
				return
			}
			inBranch, err := compileSingleBranch(schemaMeta, fmt.Sprintf("urn:inferyard:schema:config_input:%d", i), branchMap, defs, false)
			if err != nil {
				configSchemasErr = err
				return
			}
			configInputBranches[i] = inBranch

			fullBranch, err := compileSingleBranch(schemaMeta, fmt.Sprintf("urn:inferyard:schema:config:%d", i), branchMap, defs, true)
			if err != nil {
				configSchemasErr = err
				return
			}
			configFullBranches[i] = fullBranch
		}
	})
	return configSchemasErr
}

func compileSingleBranch(schemaMeta, urn string, branch, defs map[string]any, requireDefaults bool) (compiledBranch, error) {
	clonedBranch := deepCopyMap(branch)
	clonedDefs := deepCopyMap(defs)
	if requireDefaults {
		promoteDefaultsRequired(clonedBranch, clonedDefs)
	}
	if schemaMeta != "" {
		clonedBranch["$schema"] = schemaMeta
	}
	clonedBranch["$id"] = urn
	if clonedDefs != nil {
		clonedBranch["$defs"] = clonedDefs
	}
	encoded, err := json.Marshal(clonedBranch)
	if err != nil {
		return compiledBranch{}, err
	}
	sch, err := schemas.CompileBytes(urn, encoded)
	if err != nil {
		return compiledBranch{}, err
	}
	return compiledBranch{schema: sch, root: clonedBranch, defs: clonedDefs}, nil
}

func promoteDefaultsRequired(branch, defs map[string]any) {
	props, _ := branch["properties"].(map[string]any)
	req := toStringSlice(branch["required"])
	for section, defaults := range ConfigDefaults() {
		if !slices.Contains(req, section) {
			req = append(req, section)
		}
		secNode, _ := props[section].(map[string]any)
		if secNode == nil {
			continue
		}
		target := secNode
		if ref, ok := secNode["$ref"].(string); ok {
			const prefix = "#/$defs/"
			if len(ref) > len(prefix) && ref[:len(prefix)] == prefix {
				if defNode, ok := defs[ref[len(prefix):]].(map[string]any); ok {
					target = defNode
				}
			}
		}
		secReq := toStringSlice(target["required"])
		keys := make([]string, 0, len(defaults))
		for k := range defaults {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !slices.Contains(secReq, k) {
				secReq = append(secReq, k)
			}
		}
		target["required"] = stringSliceToAny(secReq)
	}
	branch["required"] = stringSliceToAny(req)
}

func toStringSlice(v any) []string {
	sl, _ := asSlice(v)
	out := make([]string, 0, len(sl))
	for _, item := range sl {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func stringSliceToAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func configBranchIndex(cfg map[string]any) int {
	if IsLocalConfig(cfg) {
		return 2
	}
	if eng, ok := asMap(cfg["engine"]); ok {
		if adapter, ok := eng["adapter"].(string); ok && isLabAdapter(adapter) {
			return 1
		}
	}
	return 0
}

func validateConfigSchema(kindName string, cfg map[string]any) error {
	if cfg == nil {
		return &evidence.ContractError{Field: kindName + ".schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	sv, hasSV := cfg["schema_version"]
	if !hasSV || !isStrictInt(sv) {
		return &evidence.ContractError{Field: kindName + ".schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	if iv, ok := asInt64(sv); !ok || iv != SchemaVersion {
		return &evidence.ContractError{Field: kindName + ".schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	if err := loadConfigSchemas(); err != nil {
		return err
	}
	idx := configBranchIndex(cfg)
	var branch compiledBranch
	if kindName == "config_input" {
		branch = configInputBranches[idx]
	} else {
		branch = configFullBranches[idx]
	}
	if err := checkStrictTypes(cfg, branch.root, branch.defs, kindName); err != nil {
		return err
	}
	return validateAgainstCompiled(branch.schema, cfg, kindName)
}

func validateAgainstCompiled(sch *jsonschema.Schema, val any, root string) error {
	raw, err := canonicaljson.Marshal(val, canonicaljson.Options{})
	if err != nil {
		return &evidence.ContractError{Field: root, Reason: "invalid type or non-finite number"}
	}
	normDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return &evidence.ContractError{Field: root, Reason: "invalid type or non-finite number"}
	}
	if err := sch.Validate(normDoc); err != nil {
		return schemaErrorToContract(err, root)
	}
	return nil
}
