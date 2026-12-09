//go:build release

package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
)

func TestReleaseIgnoresDevelopmentHostStateEnv(t *testing.T) {
	t.Setenv("INFERYARD_DEV_HOST_STATE_PATH", "/tmp/isolated-host-state.json")
	var opts core.Options
	applyDevelopmentOptions(&opts)
	if opts.HostStatePath != "" {
		t.Fatalf("release unexpectedly honored INFERYARD_DEV_HOST_STATE_PATH: %q", opts.HostStatePath)
	}
}

func TestReleaseDoesNotExposeDevelopmentFlags(t *testing.T) {
	var help bytes.Buffer
	if _, err := parseOptions([]string{"--help"}, &help); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	for _, token := range []string{"dev-profile", "dev-assets", "dev-ro-models", "dev-ro-engines", "dev-cli", "dev-label", "dev-status"} {
		if strings.Contains(help.String(), token) {
			t.Fatalf("release help exposes %s: %s", token, help.String())
		}
	}
	for _, arg := range []string{"--dev-profile=/tmp/p", "--dev-ro-models=/tmp/m", "--dev-ro-engines=/tmp/e", "--dev-cli=/tmp/cli", "--dev-status=/tmp/s.json"} {
		var out bytes.Buffer
		if _, err := parseOptions([]string{arg}, &out); err == nil {
			t.Fatalf("release accepted %s", arg)
		}
	}
}
