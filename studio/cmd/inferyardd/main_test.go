package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestInferyarddVersionAndUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--version exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.HasPrefix(strings.TrimSpace(stdout.String()), "inferyardd ") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"unknown-subcmd"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 for unknown subcommand, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unknown command") {
		t.Fatalf("expected unknown command error, got %q", stderr.String())
	}
}

func TestInferyarddRejectsTestOnlyFlagsAndMissingRequiredArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"node", "serve", "--sleep-helper"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 for unsupported --sleep-helper flag, got %d", code)
	}

	stderr.Reset()
	if code := run([]string{"service", "start", "--id", "svc-1"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 when --cmd missing, got %d", code)
	}
	if !strings.Contains(stderr.String(), "--id and --cmd are required") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{"job", "enqueue"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 when job --id missing, got %d", code)
	}
	if !strings.Contains(stderr.String(), "--id is required") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}
