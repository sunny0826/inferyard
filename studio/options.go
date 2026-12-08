package main

import (
	"flag"
	"fmt"
	"io"
)

type startupOptions struct {
	debugUI         bool
	mcpMode         bool
	mcpEndpointFile string
	devProfile      string
	devAssets       string
	devROModels     []string
	devROEngines    []string
	devCLI          string
	devLabel        string
	devStatus       string
}

func parseOptions(args []string, output io.Writer) (startupOptions, error) {
	if len(args) > 0 && args[0] == "mcp" {
		return parseMCPOptions(args[1:], output)
	}
	var options startupOptions
	flags := flag.NewFlagSet("inferyard-studio", flag.ContinueOnError)
	flags.SetOutput(output)
	registerDebugUI(flags, &options)
	registerDevelopment(flags, &options)
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	if flags.NArg() != 0 {
		return options, fmt.Errorf("unexpected argument: %s", flags.Arg(0))
	}
	devVisited := false
	emptyDevStatus := false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "dev-profile", "dev-assets", "dev-ro-models", "dev-ro-engines", "dev-cli", "dev-label", "dev-status":
			devVisited = true
			if f.Name == "dev-status" && f.Value.String() == "" {
				emptyDevStatus = true
			}
		}
	})
	if devVisited && options.debugUI {
		return options, fmt.Errorf("development flags and --debug-ui are mutually exclusive")
	}
	if devVisited && (options.devProfile == "" || options.devCLI == "") {
		return options, fmt.Errorf("--dev-profile and --dev-cli are both required for development mode")
	}
	if emptyDevStatus {
		return options, fmt.Errorf("--dev-status path must not be empty")
	}
	return options, nil
}

func parseMCPOptions(args []string, output io.Writer) (startupOptions, error) {
	options := startupOptions{mcpMode: true}
	flags := flag.NewFlagSet("inferyard-studio mcp", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&options.mcpEndpointFile, "endpoint-file", "", "Path to running Studio mcp-endpoint.json (overrides default discovery)")
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	if flags.NArg() != 0 {
		return options, fmt.Errorf("unexpected argument: %s", flags.Arg(0))
	}
	return options, nil
}
