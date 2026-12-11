package runtime

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"inferyard/internal/adapters"
	"inferyard/internal/evidence"
)

const (
	lengthSpecMaxStringLen = 65536
	lengthExhaustedReason  = "bounded_search_did_not_find_match_not_proof_of_impossibility"
)

// LengthCounterFunc measures the verified input token count of prompt.
type LengthCounterFunc func(ctx context.Context, prompt string) (map[string]any, error)

// FitLengthResult captures the bounded exponential + binary search outcome.
type FitLengthResult struct {
	Status   string
	Prompt   *string
	Selected map[string]any
	Probes   []map[string]any
	Reason   string
}

type parsedLengthSpec struct {
	prefix          string
	suffix          string
	paddingUnit     string
	targetTokens    int64
	toleranceTokens int64
	maxRepetitions  int64
	maxProbes       int64
	maxCharacters   int64
	maxWallSeconds  int64
}

type templateCounterAdapter interface {
	CountTemplate(ctx context.Context, cfg map[string]any, prompt string) (map[string]any, error)
}

type managementAdapter interface {
	Management(ctx context.Context, path string, body map[string]any, timeout time.Duration) (any, error)
}

// ValidateLengthSpec validates a prepare-length JSON spec against SPEC schema and budget invariants,
// matching cli/src/inferyard/runtime/length_prepare.py:validate_spec.
func ValidateLengthSpec(spec map[string]any) error {
	_, err := parseLengthSpec(spec)
	return err
}

func parseLengthSpec(spec map[string]any) (parsedLengthSpec, error) {
	if spec == nil || len(spec) != 9 {
		return parsedLengthSpec{}, evidence.NewEvidenceError("length_spec_invalid")
	}
	readStr := func(key string) (string, bool) {
		raw, ok := spec[key]
		if !ok {
			return "", false
		}
		s, isStr := raw.(string)
		if !isStr || utf8.RuneCountInString(s) > lengthSpecMaxStringLen {
			return "", false
		}
		return s, true
	}
	readInt := func(key string, lo, hi int64) (int64, bool) {
		raw, ok := spec[key]
		if !ok {
			return 0, false
		}
		v, isInt := strictInt64(raw)
		if !isInt || v < lo || v > hi {
			return 0, false
		}
		return v, true
	}
	prefix, ok1 := readStr("prefix")
	suffix, ok2 := readStr("suffix")
	unit, ok3 := readStr("padding_unit")
	target, ok4 := readInt("target_tokens", 1, 1_000_000)
	tol, ok5 := readInt("tolerance_tokens", 0, 100_000)
	maxRep, ok6 := readInt("max_repetitions", 0, 100_000)
	maxProbes, ok7 := readInt("max_probes", 1, 256)
	maxChars, ok8 := readInt("max_characters", 1, 65536)
	maxWall, ok9 := readInt("max_wall_seconds", 1, 600)
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7 && ok8 && ok9) {
		return parsedLengthSpec{}, evidence.NewEvidenceError("length_spec_invalid")
	}
	if unit == "" || tol >= target {
		return parsedLengthSpec{}, evidence.NewEvidenceError("length_spec_invalid_padding_or_tolerance")
	}
	if int64(utf8.RuneCountInString(prefix)+utf8.RuneCountInString(suffix)) > maxChars {
		return parsedLengthSpec{}, evidence.NewEvidenceError("length_base_text_exceeds_character_budget")
	}
	return parsedLengthSpec{
		prefix: prefix, suffix: suffix, paddingUnit: unit,
		targetTokens: target, toleranceTokens: tol, maxRepetitions: maxRep,
		maxProbes: maxProbes, maxCharacters: maxChars, maxWallSeconds: maxWall,
	}, nil
}

// CountTemplate counts rendered template tokens via adapter.CountTemplate (or /apply-template + /tokenize),
// matching cli/src/inferyard/runtime/length_prepare.py:count_template.
func CountTemplate(
	ctx context.Context,
	adapter adapters.Adapter,
	cfg map[string]any,
	prompt string,
) (map[string]any, error) {
	if tc, ok := adapter.(templateCounterAdapter); ok {
		return tc.CountTemplate(ctx, cfg, prompt)
	}
	if ma, ok := adapter.(managementAdapter); ok {
		return countTemplateViaManagement(ctx, adapter, ma, cfg, prompt)
	}
	return adapter.TokenBudget(ctx, cfg, prompt)
}

func countTemplateViaManagement(
	ctx context.Context,
	adapter adapters.Adapter,
	ma managementAdapter,
	cfg map[string]any,
	prompt string,
) (map[string]any, error) {
	body := adapter.RequestBody(cfg, prompt, false)
	tplVal, err := ma.Management(ctx, "/apply-template", map[string]any{
		"messages":              body["messages"],
		"add_generation_prompt": true,
		"chat_template_kwargs":  body["chat_template_kwargs"],
	}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	tplMap := asMap(tplVal)
	rendered, ok := tplMap["prompt"].(string)
	if tplMap == nil || !ok {
		return nil, &evidence.PreflightError{Code: "template_render_unverified"}
	}
	tokVal, err := ma.Management(ctx, "/tokenize", map[string]any{
		"content":       rendered,
		"add_special":   true,
		"parse_special": true,
	}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	tokMap := asMap(tokVal)
	ids, ok := tokMap["tokens"].([]any)
	if tokMap == nil || !ok {
		return nil, &evidence.PreflightError{Code: "token_count_unverified"}
	}
	for _, item := range ids {
		if id, nOK := strictExactInt64(item); !nOK || id < 0 {
			return nil, &evidence.PreflightError{Code: "token_count_unverified"}
		}
	}
	maxTokens, _ := strictInt64(asMap(cfg["generation"])["max_tokens"])
	return map[string]any{
		"input_tokens":           int64(len(ids)),
		"output_budget":          maxTokens,
		"template_prompt_sha256": evidence.SHA256Bytes([]byte(rendered)),
		"source":                 "apply-template+tokenize:add_special,parse_special",
		"verification":           "verified",
	}, nil
}

// FitLength runs bounded exponential + binary search to fit prompt token length within tolerance,
// matching cli/src/inferyard/runtime/length_prepare.py:fit_length.
func FitLength(
	ctx context.Context,
	spec map[string]any,
	counter LengthCounterFunc,
	observe func(map[string]any) error,
) (FitLengthResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	parsed, err := parseLengthSpec(spec)
	if err != nil {
		return FitLengthResult{}, err
	}
	return fitLengthParsed(ctx, parsed, counter, observe)
}

func fitLengthParsed(
	ctx context.Context,
	spec parsedLengthSpec,
	counter LengthCounterFunc,
	observe func(map[string]any) error,
) (FitLengthResult, error) {
	baseRunes := int64(utf8.RuneCountInString(spec.prefix) + utf8.RuneCountInString(spec.suffix))
	unitRunes := int64(utf8.RuneCountInString(spec.paddingUnit))
	limit := min(spec.maxRepetitions, (spec.maxCharacters-baseRunes)/unitRunes)

	tried := map[int64]bool{}
	trace := []map[string]any{}
	var low, high, candidate int64
	hasHigh := false

	for int64(len(trace)) < spec.maxProbes {
		if err := ctx.Err(); err != nil {
			return FitLengthResult{Probes: trace}, err
		}
		if tried[candidate] || candidate < 0 || candidate > limit {
			break
		}
		tried[candidate] = true
		prompt := spec.prefix + strings.Repeat(spec.paddingUnit, int(candidate)) + spec.suffix
		measurement, err := counter(ctx, prompt)
		if err != nil {
			return FitLengthResult{Probes: trace}, err
		}
		count, ok := strictExactInt64(measurement["input_tokens"])
		if !ok || count < 0 || asString(measurement["verification"]) != "verified" {
			return FitLengthResult{Probes: trace}, evidence.NewEvidenceError("length_counter_unverified")
		}
		record := map[string]any{
			"repetitions":   candidate,
			"prompt_sha256": evidence.SHA256Bytes([]byte(prompt)),
			"measurement":   measurement,
		}
		trace = append(trace, record)
		if observe != nil {
			if err := observe(record); err != nil {
				return FitLengthResult{Probes: trace}, err
			}
		}
		diff := count - spec.targetTokens
		if diff < 0 {
			diff = -diff
		}
		if diff <= spec.toleranceTokens {
			matched := prompt
			return FitLengthResult{Status: "matched", Prompt: &matched, Selected: record, Probes: trace}, nil
		}
		if count < spec.targetTokens {
			low = candidate
			if hasHigh {
				candidate = (low + high) / 2
			} else {
				candidate = min(limit, max(int64(1), candidate*2))
			}
		} else {
			high = candidate
			hasHigh = true
			candidate = (low + high) / 2
		}
	}
	return FitLengthResult{
		Status: "search_exhausted",
		Probes: trace,
		Reason: lengthExhaustedReason,
	}, nil
}

func strictExactInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint64:
		if x <= (1<<63 - 1) {
			return int64(x), true
		}
	}
	return 0, false
}
