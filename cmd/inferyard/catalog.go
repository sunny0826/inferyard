package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"inferyard/internal/catalog"
)

var (
	validCatalogIntents = map[string]bool{
		"all": true, "balanced": true, "coding": true, "fast": true, "quality": true, "long_context": true,
	}
	validCatalogCurations = map[string]bool{
		"all": true, "verified": true, "pending": true,
	}
)

func runCatalog(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("catalog", "expected subcommand: list | recommend | verify | refresh | pending | plan-matrix | import-evidence | add | build-bundle")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard catalog <list | recommend | verify | refresh | pending | plan-matrix | import-evidence | add | build-bundle> [options]")
		return exitOK
	}
	switch args[0] {
	case "list":
		return runCatalogRecommend("catalog list", "listed", args[1:])
	case "recommend":
		return runCatalogRecommend("catalog recommend", "recommended", args[1:])
	case "verify":
		return runCatalogVerify(args[1:])
	case "refresh":
		return runCatalogRefresh(args[1:])
	case "pending":
		return runCatalogPending(args[1:])
	case "plan-matrix":
		return runCatalogPlanMatrix(args[1:])
	case "import-evidence":
		return runCatalogImportEvidence(args[1:])
	case "add":
		return runCatalogAdd(args[1:])
	case "build-bundle":
		return runCatalogBuildBundle(args[1:])
	default:
		return emitArgumentError("catalog", "unknown subcommand: "+args[0])
	}
}

func runCatalogRecommend(cmd, okStatus string, args []string) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	intent := fs.String("intent", "all", "intent filter: all | balanced | coding | fast | quality | long_context")
	curation := fs.String("curation", "all", "curation filter: all | verified | pending")
	engine := fs.String("engine", "all", "engine filter")
	onlyCompat := fs.Bool("only-compatible", false, "include only compatible artifacts")
	hardwareJSONPath := fs.String("hardware-json", "", "hardware snapshot JSON path")
	modelsDir := fs.String("models-dir", "", "models directory override")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	trimmedIntent := strings.TrimSpace(*intent)
	if !validCatalogIntents[trimmedIntent] {
		return emitArgumentError(cmd, "invalid --intent: "+trimmedIntent)
	}
	trimmedCuration := strings.TrimSpace(*curation)
	if !validCatalogCurations[trimmedCuration] {
		return emitArgumentError(cmd, "invalid --curation: "+trimmedCuration)
	}
	var hw catalog.HardwareProfile
	if path := strings.TrimSpace(*hardwareJSONPath); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return emitIOError(cmd, err)
		}
		var check map[string]any
		if err := json.Unmarshal(raw, &check); err != nil || check == nil {
			return emitBlocked(cmd, "hardware_json", "hardware-json must be a JSON object")
		}
		hw = catalog.ExtractHardwareProfile(raw)
	} else {
		cwd, _ := os.Getwd()
		hw = catalog.DetectLocalHardware(cwd)
	}
	opts := catalog.RecommendOptions{
		Intent:         trimmedIntent,
		Curation:       trimmedCuration,
		Engine:         strings.TrimSpace(*engine),
		OnlyCompatible: *onlyCompat,
	}
	dir := strings.TrimSpace(*modelsDir)
	if dir != "" {
		snap, err := catalog.BuildRecommendationSnapshotFromProfile(canonicalPath(dir), hw, opts)
		if err != nil {
			return emitIOError(cmd, err)
		}
		return emitOK(cmd, okStatus, snap)
	}
	cat, ev, sourceKind, err := catalog.LoadBestCatalog()
	if err != nil {
		return emitIOError(cmd, err)
	}
	snap := catalog.RecommendCatalog(cat, ev, hw, opts)
	if sourceKind != "" {
		snap.SourceKind = sourceKind
	}
	return emitOK(cmd, okStatus, snap)
}

func runCatalogVerify(args []string) int {
	fs := flag.NewFlagSet("catalog verify", flag.ContinueOnError)
	modelsDir := fs.String("models-dir", "", "models directory")
	if code, ok := parseFlagSet(fs, "catalog verify", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("catalog verify", "unexpected positional arguments")
	}
	report, err := catalog.VerifyModelsDir(strings.TrimSpace(*modelsDir))
	if err != nil {
		return emitIOError("catalog verify", err)
	}
	if len(report.Errors) > 0 {
		return emitResult(exitBlocked, commandResult{
			Command:      "catalog verify",
			Status:       "invalid",
			Completeness: "incomplete",
			Limitations:  []string{"catalog_invalid"},
			Details:      report,
		})
	}
	return emitOK("catalog verify", "verified", report)
}

func runCatalogRefresh(args []string) int {
	fs := flag.NewFlagSet("catalog refresh", flag.ContinueOnError)
	targetURL := fs.String("url", "", "catalog bundle URL")
	expectedSHA := fs.String("expected-sha256", "", "expected bundle SHA-256")
	proxyOrigin := fs.String("proxy-origin", "", "proxy origin")
	if code, ok := parseFlagSet(fs, "catalog refresh", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("catalog refresh", "unexpected positional arguments")
	}
	res := catalog.RefreshRemoteWithOptions(context.Background(), catalog.RefreshOptions{
		URL:            strings.TrimSpace(*targetURL),
		ExpectedSHA256: strings.TrimSpace(*expectedSHA),
		ProxyOrigin:    strings.TrimSpace(*proxyOrigin),
	})
	switch res.Status {
	case "updated", "not_modified", "offline_fallback":
		return emitOK("catalog refresh", res.Status, res)
	default:
		return emitResult(exitBlocked, commandResult{
			Command:      "catalog refresh",
			Status:       res.Status,
			Completeness: "incomplete",
			Limitations:  []string{"catalog_refresh_failed"},
			Details:      res,
		})
	}
}

func runCatalogPending(args []string) int {
	fs := flag.NewFlagSet("catalog pending", flag.ContinueOnError)
	platform := fs.String("platform", "", "platform filter: Darwin | Windows | Linux")
	suite := fs.String("suite", "zh-core", "benchmark suite")
	modelsDir := fs.String("models-dir", "", "models directory")
	if code, ok := parseFlagSet(fs, "catalog pending", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("catalog pending", "unexpected positional arguments")
	}
	if p := strings.TrimSpace(*platform); p != "" && p != "Darwin" && p != "Windows" && p != "Linux" {
		return emitArgumentError("catalog pending", "invalid --platform: "+p)
	}
	report, err := catalog.ListPending(strings.TrimSpace(*modelsDir), strings.TrimSpace(*platform), strings.TrimSpace(*suite))
	if err != nil {
		return emitIOError("catalog pending", err)
	}
	return emitOK("catalog pending", "listed", report)
}

func runCatalogBuildBundle(args []string) int {
	fs := flag.NewFlagSet("catalog build-bundle", flag.ContinueOnError)
	modelsDir := fs.String("models-dir", "", "models directory")
	outPath := fs.String("out", "", "output catalog.bundle.json path (required)")
	shaOut := fs.String("sha256-out", "", "optional .sha256 output path")
	metaOut := fs.String("meta-out", "", "optional catalog-meta.json output path")
	sourceCommit := fs.String("source-commit", "", "optional git commit SHA")
	if code, ok := parseFlagSet(fs, "catalog build-bundle", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("catalog build-bundle", "unexpected positional arguments")
	}
	if strings.TrimSpace(*outPath) == "" {
		return emitArgumentError("catalog build-bundle", "--out is required")
	}
	res, err := catalog.BuildCatalogBundle(canonicalPath(*modelsDir), catalog.BuildBundleOptions{
		OutPath:      strings.TrimSpace(*outPath),
		SHA256Out:    strings.TrimSpace(*shaOut),
		MetaOut:      strings.TrimSpace(*metaOut),
		SourceCommit: strings.TrimSpace(*sourceCommit),
	})
	if err != nil {
		if strings.HasPrefix(err.Error(), "catalog validation failed:") {
			return emitBlocked("catalog build-bundle", "catalog", err.Error())
		}
		_, _ = fmt.Fprintf(os.Stderr, "catalog build-bundle: %v\n", err)
		return emitIOError("catalog build-bundle", err)
	}
	return emitOK("catalog build-bundle", "built", res)
}
