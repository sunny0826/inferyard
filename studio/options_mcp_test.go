package main

import (
	"bytes"
	"errors"
	"flag"
	"testing"
)

func TestParseOptionsMCPSubcommand(t *testing.T) {
	var out bytes.Buffer
	opts, err := parseOptions([]string{"mcp"}, &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.mcpMode || opts.mcpEndpointFile != "" {
		t.Fatalf("unexpected options: %+v", opts)
	}

	opts, err = parseOptions([]string{"mcp", "--endpoint-file", "/tmp/custom-mcp.json"}, &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.mcpMode || opts.mcpEndpointFile != "/tmp/custom-mcp.json" {
		t.Fatalf("unexpected options: %+v", opts)
	}

	if _, err := parseOptions([]string{"mcp", "--help"}, &out); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
	if _, err := parseOptions([]string{"mcp", "extra-arg"}, &out); err == nil {
		t.Fatal("expected unexpected positional argument error")
	}
	if _, err := parseOptions([]string{"mcp", "--debug-ui"}, &out); err == nil {
		t.Fatal("expected mcp subcommand to reject --debug-ui")
	}
}
