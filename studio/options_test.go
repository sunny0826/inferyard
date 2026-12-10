package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestParseOptionsInternalSubcommand(t *testing.T) {
	var out bytes.Buffer
	opts, err := parseOptions([]string{"_internal", "sample-memory"}, &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.internalMode || !slices.Equal(opts.internalArgs, []string{"sample-memory"}) {
		t.Fatalf("unexpected options: %+v", opts)
	}

	opts, err = parseOptions([]string{"_internal", "sample-memory", "--max-processes", "64"}, &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.internalMode || !slices.Equal(opts.internalArgs, []string{"sample-memory", "--max-processes", "64"}) {
		t.Fatalf("unexpected options: %+v", opts)
	}

	opts, err = parseOptions([]string{"_internal"}, &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.internalMode || len(opts.internalArgs) != 0 {
		t.Fatalf("unexpected bare _internal options: %+v", opts)
	}

	var helpOut bytes.Buffer
	if _, err := parseOptions([]string{"--help"}, &helpOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
	if strings.Contains(helpOut.String(), "_internal") {
		t.Fatalf("public --help must not expose _internal: %s", helpOut.String())
	}
}

func TestStudioRunInternalCommand(t *testing.T) {
	errCases := [][]string{
		nil,
		{"unknown"},
		{"sample-memory", "--max-processes", "0"},
		{"sample-memory", "--bogus"},
		{"sample-memory", "extra"},
	}
	for _, args := range errCases {
		var stdout, stderr bytes.Buffer
		if code := runInternalCommand(args, &stdout, &stderr); code != 2 {
			t.Fatalf("args=%v exit=%d, want 2 (stderr=%q)", args, code, stderr.String())
		}
		if strings.TrimSpace(stderr.String()) == "" {
			t.Fatalf("args=%v expected stderr diagnostic", args)
		}
	}

	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return
	}
	var stdout, stderr bytes.Buffer
	code := runInternalCommand([]string{"sample-memory", "--max-processes", "4"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("sample-memory exit=%d stderr=%q", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected host + done JSONL lines, got %q", stdout.String())
	}
	var first, last []any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || len(first) != 2 || first[0] != "host" {
		t.Fatalf("expected host record first, got %q (err=%v)", lines[0], err)
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || len(last) != 2 || last[0] != "done" {
		t.Fatalf("expected done record last, got %q (err=%v)", lines[len(lines)-1], err)
	}
}
