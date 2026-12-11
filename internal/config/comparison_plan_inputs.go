package config

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var experimentIDSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9_.:-]+`)

type comparisonBundleDoc struct {
	raw    []byte
	bundle map[string]any
}

type comparisonSideConfig struct {
	loaded    *LoadedConfig
	bundleRaw []byte
	bundle    map[string]any
}

type comparisonWorkloadLimit struct {
	limit int64
	total pyNum
}

func comparisonBudget(configs []map[string]any, limits []comparisonWorkloadLimit) map[string]any {
	var maxRequests int64
	maxWall := pyNum{isFloat: false, i: 0, f: 0}
	for _, item := range limits {
		maxRequests += item.limit
		maxWall = addPyNum(maxWall, item.total)
	}
	var minDisk, minMem int64
	for i, c := range configs {
		outCfg, _ := asMap(c["output"])
		d, _ := asInt64(outCfg["min_disk_bytes"])
		m, _ := asInt64(outCfg["min_available_memory_bytes"])
		if i == 0 || d > minDisk {
			minDisk = d
		}
		if i == 0 || m > minMem {
			minMem = m
		}
	}
	return map[string]any{
		"max_requests":               maxRequests,
		"max_wall_seconds":           maxWall.toAny(),
		"min_disk_bytes":             minDisk,
		"min_available_memory_bytes": minMem,
	}
}

func expandUserRaw(raw string) (string, error) {
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if raw == "~" {
			return home, nil
		}
		return evidence.JoinRaw(home, raw[2:]), nil
	}
	return raw, nil
}

func loadComparisonBundles(specs []string) (map[string]comparisonBundleDoc, []string, error) {
	knownList, err := bundles.BundleNames()
	if err != nil {
		return nil, nil, err
	}
	known := make(map[string]bool, len(knownList))
	for _, name := range knownList {
		known[name] = true
	}
	activeSpecs := specs
	if len(activeSpecs) == 0 {
		activeSpecs, err = bundles.DefaultBundles()
		if err != nil {
			return nil, nil, err
		}
	}
	documents := make(map[string]comparisonBundleDoc, len(activeSpecs))
	order := make([]string, 0, len(activeSpecs))
	for _, spec := range activeSpecs {
		var raw []byte
		if known[spec] {
			raw, err = bundles.BundleBytes(spec)
			if err != nil {
				return nil, nil, err
			}
		} else {
			expanded, expErr := expandUserRaw(spec)
			if expErr != nil {
				return nil, nil, expErr
			}
			resolved, resErr := evidence.ResolvePath(expanded)
			if resErr != nil {
				return nil, nil, resErr
			}
			raw, err = ReadDocument(resolved)
			if err != nil {
				return nil, nil, err
			}
		}
		if !utf8.Valid(raw) {
			return nil, nil, &evidence.ContractError{
				Field:  "compare_plan.bundle",
				Reason: "invalid UTF-8 bundle",
			}
		}
		parsed, pErr := canonicaljson.ParseStrict(raw)
		if pErr != nil {
			return nil, nil, &evidence.ContractError{
				Field:  "document",
				Reason: sanitizeJSONReason(pErr),
			}
		}
		if err := requireInput(parsed, "bundle"); err != nil {
			return nil, nil, err
		}
		bundleDoc, vErr := bundles.ValidateBundleBytes(raw)
		if vErr != nil {
			return nil, nil, vErr
		}
		key, kErr := ComparisonBundleKey(bundleDoc)
		if kErr != nil {
			return nil, nil, kErr
		}
		if _, dup := documents[key]; dup {
			return nil, nil, &evidence.ContractError{
				Field:  "compare_plan.bundle",
				Reason: "duplicate bundle supplied",
			}
		}
		documents[key] = comparisonBundleDoc{raw: raw, bundle: bundleDoc}
		order = append(order, key)
	}
	if len(documents) != 1 && len(documents) != 2 {
		return nil, nil, &evidence.ContractError{
			Field:  "compare_plan.bundle",
			Reason: "one or two bundles required",
		}
	}
	return documents, order, nil
}

func loadComparisonSideConfigs(paths []string) (map[string]comparisonSideConfig, []string, error) {
	if len(paths) == 0 {
		return nil, nil, &evidence.ContractError{
			Field:  "compare_plan.config",
			Reason: "at least one config per side required",
		}
	}
	result := make(map[string]comparisonSideConfig, len(paths))
	order := make([]string, 0, len(paths))
	for _, p := range paths {
		loaded, err := LoadConfigWithBundle(p)
		if err != nil {
			return nil, nil, err
		}
		key, err := ComparisonBundleKey(loaded.Bundle)
		if err != nil {
			return nil, nil, err
		}
		if _, dup := result[key]; dup {
			return nil, nil, &evidence.ContractError{
				Field:  "compare_plan.config",
				Reason: "duplicate config for one bundle",
			}
		}
		cfgBundle, _ := asMap(loaded.Config["bundle"])
		rawBundle, err := ReadDocument(stringVal(cfgBundle["path"]))
		if err != nil {
			return nil, nil, err
		}
		result[key] = comparisonSideConfig{loaded: loaded, bundleRaw: rawBundle, bundle: loaded.Bundle}
		order = append(order, key)
	}
	return result, order, nil
}

func formatPyStringList(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		escaped := strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `\'`)
		parts[i] = "'" + escaped + "'"
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func requireComparisonCoverage(
	left, right map[string]comparisonSideConfig,
	expected map[string]comparisonBundleDoc,
) error {
	for _, side := range []struct {
		label string
		cfgs  map[string]comparisonSideConfig
	}{{"left", left}, {"right", right}} {
		var missing, extra []string
		for k := range expected {
			if _, ok := side.cfgs[k]; !ok {
				missing = append(missing, k)
			}
		}
		for k := range side.cfgs {
			if _, ok := expected[k]; !ok {
				extra = append(extra, k)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		if len(missing) > 0 || len(extra) > 0 {
			msg := side.label + " configs do not cover the declared bundles"
			if len(missing) > 0 {
				msg += "; missing " + formatPyStringList(missing)
			}
			if len(extra) > 0 {
				msg += "; extra " + formatPyStringList(extra)
			}
			return &evidence.ContractError{Field: "compare_plan.bundle", Reason: msg}
		}
	}
	return nil
}

func requireComparisonBundleContent(
	left, right map[string]comparisonSideConfig,
	expected map[string]comparisonBundleDoc,
	expectedOrder []string,
) error {
	for _, key := range expectedOrder {
		want := evidence.SHA256Bytes(expected[key].raw)
		for _, side := range []struct {
			label string
			cfgs  map[string]comparisonSideConfig
		}{{"left", left}, {"right", right}} {
			if evidence.SHA256Bytes(side.cfgs[key].bundleRaw) != want {
				return &evidence.ContractError{
					Field:  "compare_plan.bundle",
					Reason: fmt.Sprintf("%s config bundle content differs for %s", side.label, key),
				}
			}
		}
	}
	return nil
}

func comparisonExperimentID(leftName, rightName, override string, hasOverride bool) (string, error) {
	if hasOverride || override != "" {
		if !identifierRe.MatchString(override) {
			return "", &evidence.ContractError{
				Field:  "compare_plan.experiment_id",
				Reason: "invalid experiment id",
			}
		}
		return override, nil
	}
	parts := make([]string, 2)
	for i, side := range []string{leftName, rightName} {
		cleaned := strings.Trim(experimentIDSanitizeRe.ReplaceAllString(side, "-"), "-")
		if cleaned == "" {
			cleaned = "engine"
		}
		parts[i] = cleaned
	}
	id := "engine-compare-" + parts[0] + "-vs-" + parts[1]
	if len(id) > 128 {
		id = id[:128]
	}
	return id, nil
}
