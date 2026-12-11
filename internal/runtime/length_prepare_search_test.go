package runtime

import (
	"context"
	"testing"

	"inferyard/internal/evidence"
)

func baseValidLengthSpec() map[string]any {
	return map[string]any{
		"prefix":           "pre",
		"suffix":           "suf",
		"padding_unit":     "词",
		"target_tokens":    int64(20),
		"tolerance_tokens": int64(1),
		"max_repetitions":  int64(50),
		"max_probes":       int64(20),
		"max_characters":   int64(100),
		"max_wall_seconds": int64(30),
	}
}

func TestLengthPrepareValidateSpecAndFitLength(t *testing.T) {
	if err := ValidateLengthSpec(baseValidLengthSpec()); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}

	invalidCases := []struct {
		name   string
		mutate func(m map[string]any)
		code   string
	}{
		{"extra_field", func(m map[string]any) { m["extra"] = 1 }, "length_spec_invalid"},
		{"missing_field", func(m map[string]any) { delete(m, "suffix") }, "length_spec_invalid"},
		{"bool_as_int", func(m map[string]any) { m["max_probes"] = true }, "length_spec_invalid"},
		{"zero_probes", func(m map[string]any) { m["max_probes"] = int64(0) }, "length_spec_invalid"},
		{"empty_padding", func(m map[string]any) { m["padding_unit"] = "" }, "length_spec_invalid_padding_or_tolerance"},
		{"tol_ge_target", func(m map[string]any) { m["tolerance_tokens"] = int64(20) }, "length_spec_invalid_padding_or_tolerance"},
		{"base_exceeds_chars", func(m map[string]any) { m["max_characters"] = int64(5) }, "length_base_text_exceeds_character_budget"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			m := baseValidLengthSpec()
			tc.mutate(m)
			err := ValidateLengthSpec(m)
			if !evidence.IsEvidenceCode(err, tc.code) {
				t.Fatalf("got err=%v, want EvidenceError(%s)", err, tc.code)
			}
		})
	}

	// Unverified counter rejected.
	_, err := FitLength(context.Background(), baseValidLengthSpec(), func(_ context.Context, _ string) (map[string]any, error) {
		return map[string]any{"input_tokens": int64(10), "verification": "unverified"}, nil
	}, nil)
	if !evidence.IsEvidenceCode(err, "length_counter_unverified") {
		t.Fatalf("expected length_counter_unverified, got %v", err)
	}

	// Float input_tokens rejected (matches Python `type(count) is not int`).
	_, err = FitLength(context.Background(), baseValidLengthSpec(), func(_ context.Context, _ string) (map[string]any, error) {
		return map[string]any{"input_tokens": float64(10), "verification": "verified"}, nil
	}, nil)
	if !evidence.IsEvidenceCode(err, "length_counter_unverified") {
		t.Fatalf("expected length_counter_unverified for float, got %v", err)
	}

	// Unreachable target returns search_exhausted with canonical reason.
	res, err := FitLength(context.Background(), baseValidLengthSpec(), func(_ context.Context, _ string) (map[string]any, error) {
		return map[string]any{"input_tokens": int64(100), "verification": "verified"}, nil
	}, nil)
	if err != nil || res.Status != "search_exhausted" || res.Prompt != nil || res.Reason != lengthExhaustedReason {
		t.Fatalf("unexpected search_exhausted result: res=%+v err=%v", res, err)
	}
}
