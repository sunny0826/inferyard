package config

import (
	"runtime"

	"inferyard/internal/evidence"
)

var legacyPathFields = [][2]string{
	{"model", "local_path"},
	{"model", "template_path"},
	{"engine", "binary_path"},
	{"engine", "runtime_library_manifest"},
	{"bundle", "path"},
	{"output", "root"},
}

var localPathFields = [][2]string{
	{"model", "local_path"},
	{"model", "template_path"},
	{"engine", "installation_path"},
	{"engine", "working_directory"},
	{"engine", "polystrata_config_path"},
	{"endpoint", "binding_path"},
	{"bundle", "path"},
	{"output", "root"},
}

func configPathFields(cfg map[string]any) [][2]string {
	fields := legacyPathFields
	if IsLocalConfig(cfg) {
		fields = localPathFields
	}
	out := make([][2]string, 0, len(fields))
	for _, pair := range fields {
		sec, ok := asMap(cfg[pair[0]])
		if !ok {
			continue
		}
		if _, exists := sec[pair[1]]; exists {
			out = append(out, pair)
		}
	}
	return out
}

// NormalizeConfig applies CONFIG_DEFAULTS, validates runtime config semantics, and
// resolves all relative path fields against baseDir.
func NormalizeConfig(raw map[string]any, baseDir string) (map[string]any, error) {
	return normalizeConfigDict(raw, baseDir, true, false)
}

func normalizeConfigDict(
	incoming map[string]any, baseDir string, applyDefaults, skipWinAbsOnWindows bool,
) (map[string]any, error) {
	if incoming == nil {
		return nil, &evidence.ContractError{Field: "config", Reason: "invalid schema version"}
	}
	normalized := deepCopyMap(incoming)
	if applyDefaults {
		if err := requireInput(normalized, "config"); err != nil {
			return nil, err
		}
		if err := validateConfigDocument("config_input", normalized); err != nil {
			return nil, err
		}
		for section, defaults := range ConfigDefaults() {
			target, ok := asMap(normalized[section])
			if !ok {
				target = map[string]any{}
				normalized[section] = target
			}
			for key, val := range defaults {
				if _, exists := target[key]; !exists {
					target[key] = deepCopyValue(val)
				}
			}
		}
	}
	if err := ValidateRuntimeConfig(normalized); err != nil {
		return nil, err
	}
	eng, _ := asMap(normalized["engine"])
	adapter, _ := eng["adapter"].(string)
	isLab := isLabAdapter(adapter)
	skipWinAbs := isLab && (skipWinAbsOnWindows || runtime.GOOS != "windows")

	for _, pair := range configPathFields(normalized) {
		sec, _ := asMap(normalized[pair[0]])
		rawPath, _ := sec[pair[1]].(string)
		if skipWinAbs && isWindowsAbsPath(rawPath) {
			continue
		}
		resolved, err := resolveFrom(baseDir, rawPath)
		if err != nil {
			return nil, err
		}
		sec[pair[1]] = resolved
	}
	modelCfg, _ := asMap(normalized["model"])
	if rawLedger, exists := modelCfg["component_ledger_path"]; exists && !isLab {
		if s, ok := rawLedger.(string); ok {
			resolved, err := resolveFrom(baseDir, s)
			if err != nil {
				return nil, err
			}
			modelCfg["component_ledger_path"] = resolved
		}
	}
	evCfg, _ := asMap(normalized["evidence"])
	for _, key := range []string{"parameter_evidence", "service_evidence"} {
		items, _ := stringSlice(evCfg[key])
		resolved := make([]any, len(items))
		for i, item := range items {
			p, err := resolveFrom(baseDir, item)
			if err != nil {
				return nil, err
			}
			resolved[i] = p
		}
		evCfg[key] = resolved
	}
	return normalized, nil
}
