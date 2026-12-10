package main

import (
	"flag"
	"io"
	"strings"

	"inferyard/internal/bundles"
	"inferyard/internal/catalogue"
)

func runBundles(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("bundles", "expected subcommand: list | verify")
	}
	switch args[0] {
	case "list":
		if len(args) > 1 {
			return emitArgumentError("bundles list", "unexpected arguments: "+strings.Join(args[1:], " "))
		}
		details, err := bundles.List()
		if err != nil {
			return handleContractOrIOError("bundles list", err)
		}
		return emitOK("bundles list", "listed", details)
	case "verify":
		if len(args) > 2 {
			return emitArgumentError("bundles verify", "expected at most one bundle target path")
		}
		target := ""
		if len(args) == 2 {
			target = args[1]
		}
		details, err := bundles.Verify(target)
		if err != nil {
			return handleContractOrIOError("bundles verify", err)
		}
		return emitOK("bundles verify", "verified", details)
	default:
		return emitArgumentError("bundles", "unknown subcommand: "+args[0])
	}
}

func runCatalogue(args []string) int {
	fs := flag.NewFlagSet("catalogue", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	kind := fs.String("kind", "", "catalogue kind: methods | metrics | components")
	if err := fs.Parse(args); err != nil {
		return emitArgumentError("catalogue", err.Error())
	}
	if fs.NArg() > 0 {
		return emitArgumentError("catalogue", "unexpected positional arguments")
	}
	if strings.TrimSpace(*kind) == "" {
		return emitArgumentError("catalogue", "--kind is required (methods | metrics | components)")
	}
	details, err := catalogue.ByKind(*kind)
	if err != nil {
		return handleContractOrIOError("catalogue", err)
	}
	return emitOK("catalogue", "listed", details)
}
