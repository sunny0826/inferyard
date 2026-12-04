package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLlamaCppReadableLabel(t *testing.T) {
	cases := map[string]string{
		"llama-cpp-prism-b12232-f702476": "llama.cpp · PrismML · b12232",
		"prism-b10743-adfffbe":           "llama.cpp · PrismML · b10743",
		"llama-cpp-b6000":                "llama.cpp · b6000",
		"llama-cpp-upstream-v1.0.0":      "llama.cpp · v1.0.0",
		"v1.0.0":                         "llama.cpp · v1.0.0",
		"llama-prism-b10743-2":           "llama.cpp · PrismML · b10743",
		"custom-engine":                  "",
		"mlx-lm-0.32.2":                  "",
		"llama-safe":                     "",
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

func TestEngineReadableNameFormatting(t *testing.T) {
	tmp := t.TempDir()

	cudaDir := filepath.Join(tmp, "llama-prism-b10743")
	if err := os.MkdirAll(cudaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cudaDir, "runtime-receipt.json"), []byte(`{"mode":"cuda","engine_release":"prism-b10743-adfffbe"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := engineReadableName(filepath.Join(cudaDir, "llama-server.exe"), "", ""); got != "llama.cpp · PrismML · b10743 · CUDA" {
		t.Fatalf("CUDA receipt name = %q, want %q", got, "llama.cpp · PrismML · b10743 · CUDA")
	}
	if got := engineReadableName(filepath.Join(tmp, "llama-cpp-b6000", "llama-server"), "llama-cpp-b6000", ""); got != "llama.cpp · b6000" {
		t.Fatalf("upstream llama-server name = %q, want %q", got, "llama.cpp · b6000")
	}
	if got := engineReadableName(filepath.Join(tmp, "my-build", "llama-server"), "my-build", ""); got != "my-build · llama-server" {
		t.Fatalf("custom folder name = %q, want %q", got, "my-build · llama-server")
	}
	if got := engineReadableName(filepath.Join(tmp, "v1.0.0", "custom-server"), "v1.0.0", ""); got != "v1.0.0 · custom-server" {
		t.Fatalf("non-llama-server binary should not be relabeled: got %q", got)
	}
}

func TestUnreceiptedAndInstallationLlamaCppNames(t *testing.T) {
	tmp := t.TempDir()

	entries := []registryEntry{
		{path: filepath.Join(tmp, "llama-b11146", "llama-server"), source: "engines"},
		{path: filepath.Join(tmp, "llama-b11147", "bin", "llama-server"), source: "engines"},
		{path: filepath.Join(tmp, "llama-cpp-prism-b12232-f702476", "llama-server"), source: "engines"},
		{path: filepath.Join(tmp, "llama", "llama-server"), source: "engines"},
	}
	nameEntries(entries, true)
	want := []string{
		"llama.cpp · b11146",
		"llama.cpp · b11147",
		"llama.cpp · PrismML · b12232",
		"llama · llama-server",
	}
	for i, w := range want {
		if entries[i].engine.Name != w {
			t.Fatalf("entry[%d].Name = %q, want %q", i, entries[i].engine.Name, w)
		}
	}

	instDir := filepath.Join(tmp, "engine-installations")
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	brewInst := filepath.Join(instDir, "llama-cpp-homebrew.json")
	if err := os.WriteFile(brewInst, []byte(`{"family":"llama-cpp","executable":"/opt/homebrew/bin/llama-server","working_directory":"/opt/homebrew/bin"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	releaseInst := filepath.Join(instDir, "llama-cpp-b11146.json")
	if err := os.WriteFile(releaseInst, []byte(`{"family":"llama-cpp","executable":"/tmp/llama-b11146/bin/llama-server","working_directory":"/tmp/llama-b11146/bin"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	prismInst := filepath.Join(instDir, "llama-cpp-prism.json")
	if err := os.WriteFile(prismInst, []byte(`{"family":"llama-cpp","version":"prism-b12232-f702476","executable":"/tmp/custom/llama-server"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	instEntries := installationEntries([]string{brewInst, releaseInst, prismInst})
	nameEntries(instEntries, true)
	wantInst := []string{
		"llama.cpp",
		"llama.cpp · b11146",
		"llama.cpp · PrismML · b12232",
	}
	for i, w := range wantInst {
		if instEntries[i].engine.Name != w {
			t.Fatalf("instEntries[%d].Name = %q, want %q", i, instEntries[i].engine.Name, w)
		}
	}
}
