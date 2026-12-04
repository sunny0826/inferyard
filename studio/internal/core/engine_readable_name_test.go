package core

import "testing"

func TestLlamaCppReadableLabel(t *testing.T) {
	cases := map[string]string{
		"llama-cpp-prism-b12232-f702476": "llama.cpp · PrismML · b12232",
		"prism-b10743-adfffbe":           "llama.cpp · PrismML · b10743",
		"llama-cpp-b6000":                "llama.cpp · b6000",
		"llama-cpp-upstream-v1.0.0":      "llama.cpp · v1.0.0",
		"v1.0.0":                         "llama.cpp · v1.0.0",
		"llama-prism-b10743-2":           "llama.cpp · PrismML · b10743",
	}
	for in, want := range cases {
		got, ok := llamaCppReadableLabel(in)
		if want == "" {
			if ok {
				t.Fatalf("%q unexpectedly matched: %q", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Fatalf("%q = %q, %v; want %q", in, got, ok, want)
		}
	}
}
