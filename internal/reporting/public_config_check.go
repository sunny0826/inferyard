package reporting

import (
	"context"
	"encoding/json"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

var (
	publicRequiredConfigFields = map[string]bool{
		"generation.stop":            true,
		"execution.probe_prompt":     true,
		"execution.warmup_prompt":    true,
		"conditions.background_load": true,
		"conditions.profile":         true,
		"conditions.governor":        true,
		"conditions.epp":             true,
	}

	publicConfigCheckLimitations = []string{
		"freeze_plan_and_runtime_preflight_required",
		"device_equivalence_not_verified",
	}
)

func loadBundleFromConfig(cfg map[string]any) (map[string]any, error) {
	bundlePath, ok := asMap(cfg["bundle"])["path"].(string)
	if !ok || bundlePath == "" {
		return nil, evidence.NewEvidenceError("invalid_verify_artifact")
	}
	resolved, err := evidence.ResolvePath(bundlePath)
	if err != nil {
		return nil, err
	}
	raw, err := config.ReadDocument(resolved)
	if err != nil {
		return nil, err
	}
	return bundles.ValidateBundleBytes(raw)
}

// CheckPublicConfig compares a normalized local configuration against a public package's
// declared identities, recipe, reproduction settings, and portable startup bindings,
// matching cli/src/inferyard/config/public_config_check.py:check_config.
func CheckPublicConfig(ctx context.Context, outDir string, cfg map[string]any) (map[string]any, bool, []string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, false, nil, err
		}
	}
	if cfg == nil {
		return nil, false, nil, evidence.NewEvidenceError("invalid_verify_artifact")
	}
	bundleDoc, err := loadBundleFromConfig(cfg)
	if err != nil {
		return nil, false, nil, err
	}
	return checkPublicConfigWithBundle(outDir, cfg, bundleDoc)
}

func checkPublicConfigWithBundle(outDir string, cfg, bundle map[string]any) (map[string]any, bool, []string, error) {
	candPath, err := evidence.LocalFile(outDir, "candidate.json")
	if err != nil {
		return nil, false, nil, err
	}
	candidate, err := evidence.ReadJSONObject(candPath)
	if err != nil {
		return nil, false, nil, err
	}
	reproduction := asMap(candidate["reproduction"])
	identities := asMap(candidate["identities"])
	recipe := asMap(candidate["recipe"])
	if reproduction == nil || identities == nil || recipe == nil {
		return nil, false, nil, evidence.NewEvidenceError("invalid_verify_artifact")
	}

	mismatchSet := make(map[string]bool)
	check := func(label string, observed, expected any) {
		if !pyValuesEqual(observed, expected) {
			mismatchSet[label] = true
		}
	}

	for _, item := range [][3]string{
		{"template_sha256", "model", "template_sha256"},
		{"engine_sha256", "engine", "binary_sha256"},
	} {
		sec := asMap(cfg[item[1]])
		val, exists := sec[item[2]]
		if !exists {
			return nil, false, nil, evidence.NewEvidenceError("invalid_verify_artifact")
		}
		check(item[0], val, identities[item[0]])
	}
	bundleSHA, err := canonicalDigest(bundle)
	if err != nil {
		return nil, false, nil, err
	}
	check("bundle_sha256", bundleSHA, identities["bundle_sha256"])

	for _, section := range []string{"generation", "conditions"} {
		cfgSec := asMap(cfg[section])
		for k, v := range asMap(recipe[section]) {
			check(section+"."+k, cfgSec[k], v)
		}
	}
	for _, section := range []string{"generation", "conditions", "execution", "telemetry"} {
		cfgSec := asMap(cfg[section])
		for k, v := range asMap(reproduction[section]) {
			if k == "stop_sequences_empty" {
				check("generation.stop_sequences_empty", isEmptyJSONList(asMap(cfg["generation"])["stop"]), v)
			} else if v != nil {
				check(section+"."+k, cfgSec[k], v)
			}
		}
	}

	reqMap := asMap(reproduction["locally_required_sha256"])
	reqFields := make([]string, 0, len(reqMap))
	for field := range reqMap {
		reqFields = append(reqFields, field)
	}
	sort.Strings(reqFields)
	for _, field := range reqFields {
		if !publicRequiredConfigFields[field] {
			return nil, false, nil, evidence.NewEvidenceError("unknown_public_required_field")
		}
		section, key, _ := strings.Cut(field, ".")
		sec := asMap(cfg[section])
		val, exists := sec[key]
		if !exists {
			return nil, false, nil, evidence.NewEvidenceError("invalid_verify_artifact")
		}
		fp, err := canonicalDigest(val)
		if err != nil {
			return nil, false, nil, err
		}
		check(field, fp, reqMap[field])
	}

	startup, err := portableStartup(cfg)
	if err != nil {
		return nil, false, nil, err
	}
	check("startup", startup, reproduction["startup"])

	mismatched := make([]string, 0, len(mismatchSet))
	for k := range mismatchSet {
		mismatched = append(mismatched, k)
	}
	sort.Strings(mismatched)
	matched := len(mismatched) == 0
	lims := append([]string(nil), publicConfigCheckLimitations...)
	details := map[string]any{
		"declared_configuration_matches": matched,
		"mismatched_fields":              mismatched,
		"artifact_bytes_verified":        false,
		"runtime_verified":               false,
		"ready_to_run":                   false,
		"limitations":                    append([]string(nil), lims...),
	}
	return details, matched, lims, nil
}

func pyToRat(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case int:
		return new(big.Rat).SetInt64(int64(n)), true
	case int64:
		return new(big.Rat).SetInt64(n), true
	case int32:
		return new(big.Rat).SetInt64(int64(n)), true
	case *big.Int:
		if n == nil {
			return nil, false
		}
		return new(big.Rat).SetInt(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(n), true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(f), true
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, false
			}
			return new(big.Rat).SetFloat64(f), true
		}
		bi, ok := new(big.Int).SetString(s, 10)
		if !ok {
			return nil, false
		}
		return new(big.Rat).SetInt(bi), true
	default:
		return nil, false
	}
}

func pyAsSlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, s != nil
	case []string:
		if s == nil {
			return nil, false
		}
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out, true
	case []map[string]any:
		if s == nil {
			return nil, false
		}
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}

func pyValuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if ba, okA := a.(bool); okA {
		bb, okB := b.(bool)
		return okB && ba == bb
	}
	if _, okB := b.(bool); okB {
		return false
	}
	if sa, okA := a.(string); okA {
		sb, okB := b.(string)
		return okB && sa == sb
	}
	if ra, okA := pyToRat(a); okA {
		rb, okB := pyToRat(b)
		return okB && ra.Cmp(rb) == 0
	}
	if sa, okA := pyAsSlice(a); okA {
		sb, okB := pyAsSlice(b)
		if !okB || len(sa) != len(sb) {
			return false
		}
		for i := range sa {
			if !pyValuesEqual(sa[i], sb[i]) {
				return false
			}
		}
		return true
	}
	if ma, okA := a.(map[string]any); okA {
		mb, okB := b.(map[string]any)
		if !okB || len(ma) != len(mb) {
			return false
		}
		for k, va := range ma {
			vb, exists := mb[k]
			if !exists || !pyValuesEqual(va, vb) {
				return false
			}
		}
		return true
	}
	return false
}
