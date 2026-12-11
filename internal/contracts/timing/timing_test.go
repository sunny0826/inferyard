package timing

import (
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestCaptureTimingsCases(t *testing.T) {
	type expect struct {
		missingReason any
		speculative   bool
		cacheN        any
		promptN       any
		predictedN    any
		promptMS      any
		predictedMS   any
		hasPredRate   bool
		predRate      any
		hasPromptRate bool
		promptRate    any
	}
	cases := []struct {
		name string
		raw  any
		fin  bool
		def  string
		want expect
	}{
		{
			name: "valid_prism",
			raw:  map[string]any{"cache_n": 20, "prompt_n": 80, "prompt_ms": 400, "predicted_n": 11, "predicted_ms": 500},
			fin:  true, def: Definition,
			want: expect{cacheN: int64(20), promptN: int64(80), predictedN: int64(11), promptMS: int64(400), predictedMS: int64(500)},
		},
		{
			name: "valid_server_float_dur",
			raw:  map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 125.5, "predicted_n": 21, "predicted_ms": 1000.0},
			fin:  true, def: ServerDefinition,
			want: expect{cacheN: int64(0), promptN: int64(10), predictedN: int64(21), promptMS: 125.5, predictedMS: 1000.0},
		},
		{
			name: "speculative_flag",
			raw:  map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50, "draft_n": 4},
			fin:  true, def: Definition,
			want: expect{speculative: true, cacheN: int64(0), promptN: int64(10), predictedN: int64(5), promptMS: int64(100), predictedMS: int64(50)},
		},
		{
			name: "strata_valid_with_rate",
			raw:  map[string]any{"cache_n": 1, "prompt_n": 50, "prompt_ms": 200.0, "predicted_n": 30, "predicted_ms": 400.0, "predicted_per_second": 75.25, "draft_n_accepted": 5},
			fin:  true, def: StrataDefinition,
			want: expect{speculative: true, cacheN: int64(1), promptN: int64(50), predictedN: int64(30), promptMS: 200.0, predictedMS: 400.0, hasPredRate: true, predRate: 75.25},
		},
		{
			name: "strata_negative_rate",
			raw:  map[string]any{"cache_n": 1, "prompt_n": 50, "prompt_ms": 200.0, "predicted_n": 30, "predicted_ms": 400.0, "predicted_per_second": -1.5},
			fin:  true, def: StrataDefinition,
			want: expect{missingReason: "invalid_engine_timings", cacheN: int64(1), promptN: int64(50), predictedN: int64(30), promptMS: 200.0, predictedMS: 400.0, hasPredRate: true, predRate: nil},
		},
		{
			name: "omlx_both_rates",
			raw:  map[string]any{"cache_n": 5, "prompt_n": 100, "prompt_ms": 0.0, "predicted_n": 40, "predicted_ms": 0.0, "prompt_per_second": 512.5, "predicted_per_second": 88.0},
			fin:  true, def: OMLXDefinition,
			want: expect{cacheN: int64(5), promptN: int64(100), predictedN: int64(40), promptMS: 0.0, predictedMS: 0.0, hasPredRate: true, predRate: 88.0, hasPromptRate: true, promptRate: 512.5},
		},
		{
			name: "omlx_bad_prompt_rate",
			raw:  map[string]any{"cache_n": 5, "prompt_n": 100, "prompt_ms": 10.0, "predicted_n": 40, "predicted_ms": 10.0, "prompt_per_second": "bad"},
			fin:  true, def: OMLXDefinition,
			want: expect{missingReason: "invalid_engine_timings", cacheN: int64(5), promptN: int64(100), predictedN: int64(40), promptMS: 10.0, predictedMS: 10.0, hasPredRate: true, predRate: nil, hasPromptRate: true, promptRate: nil},
		},
		{
			name: "negative_count",
			raw:  map[string]any{"cache_n": -1, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50},
			fin:  true, def: Definition,
			want: expect{missingReason: "invalid_engine_timings"},
		},
		{
			name: "negative_duration",
			raw:  map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": -0.1, "predicted_n": 5, "predicted_ms": 50},
			fin:  true, def: Definition,
			want: expect{missingReason: "invalid_engine_timings"},
		},
		{
			name: "bool_as_int_rejected",
			raw:  map[string]any{"cache_n": true, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50},
			fin:  true, def: Definition,
			want: expect{missingReason: "invalid_engine_timings"},
		},
		{
			name: "float_as_count_rejected",
			raw:  map[string]any{"cache_n": 0.0, "prompt_n": 10, "prompt_ms": 100, "predicted_n": 5, "predicted_ms": 50},
			fin:  true, def: Definition,
			want: expect{missingReason: "invalid_engine_timings"},
		},
		{
			name: "non_dict_raw",
			raw:  "not-a-dict",
			fin:  false, def: OMLXDefinition,
			want: expect{missingReason: "invalid_engine_timings", hasPredRate: true, hasPromptRate: true},
		},
		{
			name: "zero_durations",
			raw:  map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 0, "predicted_n": 5, "predicted_ms": 0.0},
			fin:  true, def: ServerDefinition,
			want: expect{cacheN: int64(0), promptN: int64(10), predictedN: int64(5), promptMS: int64(0), predictedMS: 0.0},
		},
		{
			name: "overflow_duration",
			raw:  map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 1e16, "predicted_n": 5, "predicted_ms": 10},
			fin:  true, def: ServerDefinition,
			want: expect{missingReason: "invalid_engine_timings"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Exercise both direct Go types and canonicaljson.ParseStrict json.Number paths.
			rawBytes, err := canonicaljson.Marshal(tc.raw, canonicaljson.Options{})
			if err != nil {
				t.Fatalf("marshal raw: %v", err)
			}
			parsed, err := canonicaljson.ParseStrict(rawBytes)
			if err != nil {
				t.Fatalf("parse strict: %v", err)
			}
			got := CaptureTimings(parsed, tc.fin, tc.def)
			if got["definition"] != tc.def || got["final"] != tc.fin || got["speculative"] != tc.want.speculative {
				t.Fatalf("header mismatch: %+v", got)
			}
			if got["missing_reason"] != tc.want.missingReason {
				t.Fatalf("missing_reason = %#v, want %#v", got["missing_reason"], tc.want.missingReason)
			}
			for k, wantV := range map[string]any{
				"cache_n": tc.want.cacheN, "prompt_n": tc.want.promptN, "predicted_n": tc.want.predictedN,
				"prompt_ms": tc.want.promptMS, "predicted_ms": tc.want.predictedMS,
			} {
				if got[k] != wantV {
					t.Errorf("%s = %#v (%T), want %#v (%T)", k, got[k], got[k], wantV, wantV)
				}
			}
			if _, ok := got["predicted_per_second"]; ok != tc.want.hasPredRate {
				t.Errorf("predicted_per_second present=%v, want %v", ok, tc.want.hasPredRate)
			} else if ok && got["predicted_per_second"] != tc.want.predRate {
				t.Errorf("predicted_per_second = %#v, want %#v", got["predicted_per_second"], tc.want.predRate)
			}
			if _, ok := got["prompt_per_second"]; ok != tc.want.hasPromptRate {
				t.Errorf("prompt_per_second present=%v, want %v", ok, tc.want.hasPromptRate)
			} else if ok && got["prompt_per_second"] != tc.want.promptRate {
				t.Errorf("prompt_per_second = %#v, want %#v", got["prompt_per_second"], tc.want.promptRate)
			}
		})
	}
}
