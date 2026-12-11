//go:build !release

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"inferyard/studio/internal/core"
)

func TestDevelopmentHostStateEnvOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "host", "host-state.json")
	t.Setenv(devHostStateEnv, want)
	var opts core.Options
	applyDevelopmentOptions(&opts)
	if opts.HostStatePath != want {
		t.Fatalf("HostStatePath = %q, want %q", opts.HostStatePath, want)
	}
}

func TestDevelopmentBindingsReadOnlyAssets(t *testing.T) {
	tmp := t.TempDir()
	profile := filepath.Join(tmp, "profile")
	assets := filepath.Join(tmp, "assets")
	prodModels := filepath.Join(tmp, "prod", "models")
	extraModels := filepath.Join(tmp, "extra-models")
	prodEngines := filepath.Join(tmp, "prod", "engines")
	for _, dir := range []string{prodModels, extraModels, prodEngines} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var out bytes.Buffer
	opts, err := parseOptions([]string{
		"--dev-profile", profile,
		"--dev-assets", assets,
		"--dev-ro-models", prodModels,
		"--dev-ro-models", extraModels,
		"--dev-ro-models", prodModels,
		"--dev-ro-engines", prodEngines,
	}, &out)
	if err != nil {
		t.Fatalf("parseOptions failed: %v", err)
	}

	paths, _, _, err := developmentBindings(opts)
	if err != nil {
		t.Fatalf("developmentBindings failed: %v", err)
	}
	canonProdModels, _ := filepath.EvalSymlinks(prodModels)
	canonExtraModels, _ := filepath.EvalSymlinks(extraModels)
	canonProdEngines, _ := filepath.EvalSymlinks(prodEngines)
	if !slices.Equal(paths.ReadOnlyModels, []string{canonProdModels, canonExtraModels}) {
		t.Fatalf("unexpected ReadOnlyModels: got %v want [%s %s]", paths.ReadOnlyModels, canonProdModels, canonExtraModels)
	}
	if !slices.Equal(paths.ReadOnlyEngines, []string{canonProdEngines}) {
		t.Fatalf("unexpected ReadOnlyEngines: got %v want [%s]", paths.ReadOnlyEngines, canonProdEngines)
	}

	// Passing a regular file as --dev-ro-models must be rejected.
	badFile := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(badFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.devROModels = []string{badFile}
	if _, _, _, err := developmentBindings(opts); err == nil {
		t.Fatal("expected error for non-directory --dev-ro-models")
	}
}

func TestDevelopmentFlagsProfileOnlyAndRejectLegacyDevCLI(t *testing.T) {
	tmp := t.TempDir()
	profile := filepath.Join(tmp, "profile")
	var out bytes.Buffer
	opts, err := parseOptions([]string{"--dev-profile", profile}, &out)
	if err != nil {
		t.Fatalf("--dev-profile alone failed: %v", err)
	}
	paths, _, _, err := developmentBindings(opts)
	if err != nil || paths == nil || paths.Workspace == "" {
		t.Fatalf("developmentBindings(--dev-profile) failed: paths=%+v err=%v", paths, err)
	}
	if _, err := parseOptions([]string{"--dev-assets", filepath.Join(tmp, "assets")}, &out); err == nil {
		t.Fatal("expected error when --dev-assets is passed without --dev-profile")
	}
	if _, err := parseOptions([]string{"--dev-profile", profile, "--dev-cli", "/tmp/inferyard"}, &out); err == nil {
		t.Fatal("expected legacy --dev-cli flag to be rejected")
	}
}
