package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"inferyard/internal/catalog"
)

func runCatalog(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("catalog", "expected subcommand: list | recommend | verify | refresh | pending | build-bundle")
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
	case "build-bundle":
		return runCatalogBuildBundle(args[1:])
	default:
		return emitArgumentError("catalog", "unknown subcommand: "+args[0])
	}
}

func runCatalogRecommend(cmd, okStatus string, args []string) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	intent := fs.String("intent", "all", "intent filter")
	curation := fs.String("curation", "all", "curation filter")
	engine := fs.String("engine", "all", "engine filter")
	onlyCompat := fs.Bool("only-compatible", false, "include only compatible artifacts")
	hardwareJSONPath := fs.String("hardware-json", "", "hardware snapshot JSON path")
	modelsDir := fs.String("models-dir", "", "models directory override")
	if err := fs.Parse(args); err != nil {
		return emitArgumentError(cmd, err.Error())
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	var hwRaw []byte
	if path := strings.TrimSpace(*hardwareJSONPath); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return emitIOError(cmd, err)
		}
		var check map[string]any
		if err := json.Unmarshal(raw, &check); err != nil || check == nil {
			return emitBlocked(cmd, "hardware_json", "hardware-json must be a JSON object")
		}
		hwRaw = raw
	} else {
		hwRaw, _ = json.Marshal(map[string]any{"platform": goPlatformName()})
	}
	opts := catalog.RecommendOptions{
		Intent:         *intent,
		Curation:       *curation,
		Engine:         *engine,
		OnlyCompatible: *onlyCompat,
	}
	dir := strings.TrimSpace(*modelsDir)
	if dir != "" {
		snap, err := catalog.BuildRecommendationSnapshot(dir, hwRaw, opts)
		if err != nil {
			return emitIOError(cmd, err)
		}
		return emitOK(cmd, okStatus, snap)
	}
	cat, ev, sourceKind, err := catalog.LoadBestCatalog()
	if err != nil {
		return emitIOError(cmd, err)
	}
	hw := catalog.ExtractHardwareProfile(hwRaw)
	snap := catalog.RecommendCatalog(cat, ev, hw, opts)
	if sourceKind != "" {
		snap.SourceKind = sourceKind
	}
	return emitOK(cmd, okStatus, snap)
}

func runCatalogVerify(args []string) int {
	fs := flag.NewFlagSet("catalog verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	modelsDir := fs.String("models-dir", "", "models directory")
	if err := fs.Parse(args); err != nil {
		return emitArgumentError("catalog verify", err.Error())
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
	fs.SetOutput(io.Discard)
	targetURL := fs.String("url", "", "catalog bundle URL")
	expectedSHA := fs.String("expected-sha256", "", "expected bundle SHA-256")
	proxyOrigin := fs.String("proxy-origin", "", "proxy origin")
	if err := fs.Parse(args); err != nil {
		return emitArgumentError("catalog refresh", err.Error())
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
	fs.SetOutput(io.Discard)
	platform := fs.String("platform", "", "platform filter: Darwin | Windows | Linux")
	suite := fs.String("suite", "zh-core", "benchmark suite")
	modelsDir := fs.String("models-dir", "", "models directory")
	if err := fs.Parse(args); err != nil {
		return emitArgumentError("catalog pending", err.Error())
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
	fs.SetOutput(io.Discard)
	modelsDir := fs.String("models-dir", "", "models directory")
	outPath := fs.String("out", "", "output catalog.bundle.json path (required)")
	shaOut := fs.String("sha256-out", "", "optional .sha256 output path")
	metaOut := fs.String("meta-out", "", "optional catalog-meta.json output path")
	sourceCommit := fs.String("source-commit", "", "optional git commit SHA")
	if err := fs.Parse(args); err != nil {
		return emitArgumentError("catalog build-bundle", err.Error())
	}
	if fs.NArg() > 0 {
		return emitArgumentError("catalog build-bundle", "unexpected positional arguments")
	}
	if strings.TrimSpace(*outPath) == "" {
		return emitArgumentError("catalog build-bundle", "--out is required")
	}
	dir := strings.TrimSpace(*modelsDir)
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	res, err := catalog.BuildCatalogBundle(dir, catalog.BuildBundleOptions{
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

func goPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Darwin"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}
