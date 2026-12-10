package config

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// ConfigDefaults returns a fresh copy of CONFIG_DEFAULTS matching contracts/schemas_config.py
// (preserving int64 values including execution.idle_wait_seconds = 5).
func ConfigDefaults() map[string]map[string]any {
	return map[string]map[string]any{
		"execution": {
			"concurrency":       int64(1),
			"repeats":           int64(1),
			"order":             "fixed",
			"timeout_seconds":   int64(180),
			"warmup_count":      int64(0),
			"warmup_prompt":     "请只回答：准备就绪",
			"probe_prompt":      "请只用中文回答：中国的首都是哪里？只回答城市名。",
			"idle_wait_seconds": int64(5),
		},
		"telemetry": {
			"interval_ms":            int64(500),
			"baseline_seconds":       int64(0),
			"system_memory_required": true,
			"service_rss_required":   false,
			"window_definition":      "v1",
		},
		"evidence": {
			"parameter_evidence": []any{},
			"service_evidence":   []any{},
		},
		"output": {
			"min_disk_bytes":             int64(5 * 1024 * 1024 * 1024),
			"min_available_memory_bytes": int64(8 * 1024 * 1024 * 1024),
		},
	}
}

// ReadDocument reads at most MaxDocumentBytes from path, returning a ContractError if exceeded.
func ReadDocument(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxDocumentBytes {
		return nil, &evidence.ContractError{Field: "document", Reason: "exceeds size limit"}
	}
	return raw, nil
}

// ParseTOML strictly validates UTF-8 and decodes a TOML document into map[string]any,
// preserving int64 vs float64 distinctions.
func ParseTOML(raw []byte, errField, errReason string) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, &evidence.ContractError{Field: errField, Reason: errReason}
	}
	var doc map[string]any
	if _, err := toml.Decode(string(raw), &doc); err != nil {
		return nil, &evidence.ContractError{Field: errField, Reason: errReason}
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return normalizeTOMLValue(doc).(map[string]any), nil
}

// normalizeTOMLValue converts BurntSushi []map[string]any arrays of tables to []any
// so downstream schema validation and canonical JSON see uniform map/slice types.
func normalizeTOMLValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = normalizeTOMLValue(item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = normalizeTOMLValue(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = normalizeTOMLValue(item)
		}
		return out
	default:
		return v
	}
}

// ParseJSONObject parses strict UTF-8 JSON and requires a top-level JSON object.
func ParseJSONObject(raw []byte, errField string) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, &evidence.ContractError{Field: errField, Reason: "invalid UTF-8"}
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, &evidence.ContractError{Field: errField, Reason: sanitizeJSONReason(err)}
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, &evidence.ContractError{Field: errField, Reason: "invalid type or non-finite number"}
	}
	return obj, nil
}

func sanitizeJSONReason(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "duplicate JSON object key"):
		return "duplicate JSON key"
	case strings.Contains(msg, "non-finite JSON"):
		return "non-finite JSON number"
	default:
		return "invalid JSON syntax or nesting"
	}
}

func loadBundleDocument(bundlePath string) (string, map[string]any, error) {
	raw, err := ReadDocument(bundlePath)
	if err != nil {
		return "", nil, err
	}
	if !utf8.Valid(raw) {
		return "", nil, &evidence.ContractError{Field: "bundle", Reason: "invalid UTF-8"}
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return "", nil, &evidence.ContractError{Field: "bundle", Reason: sanitizeJSONReason(err)}
	}
	if err := requireInput(parsed, "bundle"); err != nil {
		return "", nil, err
	}
	doc, err := bundles.ValidateBundleBytes(raw)
	if err != nil {
		return "", nil, err
	}
	ver, _ := doc["version"].(string)
	return ver, doc, nil
}

// LoadConfigWithBundle loads, normalizes, and validates a .toml or .json config file
// along with its referenced bundle JSON document.
func LoadConfigWithBundle(configPath string) (*LoadedConfig, error) {
	source, err := resolvePath(configPath)
	if err != nil {
		return nil, err
	}
	raw, err := ReadDocument(source)
	if err != nil {
		return nil, err
	}
	isJSON := strings.EqualFold(filepath.Ext(source), ".json")
	var incoming map[string]any
	mediaType := "application/toml"
	if isJSON {
		mediaType = "application/json"
		incoming, err = ParseJSONObject(raw, "config")
		if err != nil {
			return nil, err
		}
	} else {
		incoming, err = ParseTOML(raw, "config", "invalid UTF-8 TOML syntax")
		if err != nil {
			return nil, err
		}
	}
	normalized, err := NormalizeConfig(incoming, filepath.Dir(source))
	if err != nil {
		return nil, err
	}
	bundleCfg, _ := asMap(normalized["bundle"])
	bundlePath, _ := bundleCfg["path"].(string)
	expectedVersion, _ := bundleCfg["version"].(string)
	bundleVersion, bundleDoc, err := loadBundleDocument(bundlePath)
	if err != nil {
		return nil, err
	}
	if bundleVersion != expectedVersion {
		return nil, &evidence.ContractError{Field: "config.bundle.version", Reason: "does not match corpus version"}
	}
	return &LoadedConfig{
		Source:          source,
		Config:          normalized,
		Bundle:          bundleDoc,
		SourceData:      raw,
		SourceMediaType: mediaType,
	}, nil
}

// LoadConfig loads, normalizes, and validates a .toml or .json config file (including its bundle).
func LoadConfig(path string) (map[string]any, error) {
	loaded, err := LoadConfigWithBundle(path)
	if err != nil {
		return nil, err
	}
	return loaded.Config, nil
}
