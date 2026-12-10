package canonicaljson

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"inferyard/internal/embedded"
)

func TestPythonFloatAndIntParity(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"0", "0"},
		{"-0", "0"},
		{"1", "1"},
		{"1.0", "1.0"},
		{"-0.0", "-0.0"},
		{"0.0", "0.0"},
		{"1e-4", "0.0001"},
		{"9.9999e-5", "9.9999e-05"},
		{"1e-5", "1e-05"},
		{"1e-07", "1e-07"},
		{"1e15", "1000000000000000.0"},
		{"1e16", "1e+16"},
		{"1e+20", "1e+20"},
		{"1.5e+20", "1.5e+20"},
		{"1e5", "100000.0"},
		{"9007199254740993", "9007199254740993"},
		{"0.538462", "0.538462"},
		{`"<>&\n\t中文😀"`, `"<>&\n\t中文😀"`},
		{`{"b":1,"a":1.0,"c":-0.0}`, `{"a":1.0,"b":1,"c":-0.0}`},
	}
	for _, tc := range cases {
		parsed, err := ParseStrict([]byte(tc.in))
		if err != nil {
			t.Fatalf("ParseStrict(%s) failed: %v", tc.in, err)
		}
		got, err := Marshal(parsed, Options{})
		if err != nil {
			t.Fatalf("Marshal(%s) failed: %v", tc.in, err)
		}
		if string(got) != tc.want {
			t.Errorf("canonical(%s) = %q, want %q", tc.in, string(got), tc.want)
		}
	}
}

func TestRejectsDuplicateKeysAndNonFinite(t *testing.T) {
	if _, err := ParseStrict([]byte(`{"a":1,"a":2}`)); err == nil {
		t.Fatal("expected error for duplicate JSON keys")
	}
	if _, err := ParseStrict([]byte(`{"a":1} trailing`)); err == nil {
		t.Fatal("expected error for trailing JSON data")
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := Marshal(bad, Options{}); err == nil {
			t.Errorf("expected error for non-finite float %v", bad)
		}
	}
}

func TestDisplaySeparatorsMatchPythonDefault(t *testing.T) {
	v, err := ParseStrict([]byte(`{"b":[1,true],"a":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := MarshalDisplay(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a": "x", "b": [1, true]}`
	if got != want {
		t.Fatalf("MarshalDisplay = %q, want %q", got, want)
	}
}

func TestZhCoreDigestsMatchPythonBaseline(t *testing.T) {
	raw, err := embedded.BenchmarksFS().Open("benchmarks/bundles/zh-core.json")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var buf strings.Builder
	var tmp [4096]byte
	for {
		n, rErr := raw.Read(tmp[:])
		if n > 0 {
			buf.Write(tmp[:n])
		}
		if rErr != nil {
			break
		}
	}
	parsed, err := ParseStrict([]byte(buf.String()))
	if err != nil {
		t.Fatal(err)
	}
	doc, ok := parsed.(map[string]any)
	if !ok {
		t.Fatal("expected object for zh-core.json")
	}
	noReviews := make(map[string]any, len(doc))
	for k, v := range doc {
		if k != "review_records" {
			noReviews[k] = v
		}
	}
	bundleDigest, err := Digest(noReviews, false)
	if err != nil {
		t.Fatal(err)
	}
	docDigest, err := Digest(noReviews, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(bundleDigest, "b5a36959") {
		t.Errorf("zh-core bundle digest (no LF) = %s, want prefix b5a36959", bundleDigest)
	}
	if !strings.HasPrefix(docDigest, "695672ff") {
		t.Errorf("zh-core document digest (with LF) = %s, want prefix 695672ff", docDigest)
	}
	// Ensure json.Number preserves big int inside Marshal.
	b, err := Marshal(json.Number("9007199254740993"), Options{})
	if err != nil || string(b) != "9007199254740993" {
		t.Errorf("big int json.Number = %q, err=%v", string(b), err)
	}
}
