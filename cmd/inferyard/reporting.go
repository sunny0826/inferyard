package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func runVerify(args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	targetPath := fs.String("path", "", "artifact directory or file to verify (required)")
	sourceRun := fs.String("source-run", "", "optional source run directory override")
	configPath := fs.String("config", "", "optional local configuration TOML/JSON path (public artifacts)")
	targetRun := fs.String("target-run", "", "optional target run directory (overhead artifacts)")
	var sourceRoots stringSliceFlag
	fs.Var(&sourceRoots, "source-root", "remap source path OLD=NEW (repeatable)")
	if code, ok := parseFlagSet(fs, "verify", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("verify", "unexpected positional arguments")
	}
	target := canonicalPath(*targetPath)
	if target == "" {
		return emitArgumentError("verify", "--path is required")
	}
	var loadedCfg map[string]any
	if flagWasSet(fs, "config") {
		cfgPath := canonicalPath(*configPath)
		if cfgPath == "" {
			cfgPath = "."
		}
		var err error
		loadedCfg, err = config.LoadConfig(cfgPath)
		if err != nil {
			return handleContractOrIOError("verify", err)
		}
	}
	srcRun := canonicalPath(*sourceRun)
	tgtRun := canonicalPath(*targetRun)
	return dispatchVerify(target, srcRun, tgtRun, loadedCfg, []string(sourceRoots))
}

func acceptsSourceRoots(kinds map[string]bool) bool {
	for k := range kinds {
		if k == "legacy-report" && kinds["comparison"] {
			continue
		}
		if k != "comparison" && k != "engine-comparison" {
			return false
		}
	}
	return len(kinds) > 0
}

func isRelativeTo(path, base string) bool {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func parseVerifySourceRoots(values []string) ([][2]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	roots := make([][2]string, 0, len(values))
	for _, entry := range values {
		oldRaw, newRaw, ok := strings.Cut(entry, "=")
		if !ok || oldRaw == "" || newRaw == "" {
			return nil, &evidence.ContractError{Field: "source_root", Reason: "expected OLD=NEW"}
		}
		resolvedOld, err := evidence.ResolvePath(oldRaw)
		if err != nil {
			return nil, err
		}
		resolvedNew, err := evidence.ResolvePath(newRaw)
		if err != nil {
			return nil, err
		}
		for _, prev := range roots {
			if isRelativeTo(resolvedOld, prev[0]) || isRelativeTo(prev[0], resolvedOld) {
				return nil, &evidence.ContractError{Field: "source_root", Reason: "overlapping source roots"}
			}
		}
		roots = append(roots, [2]string{resolvedOld, resolvedNew})
	}
	return roots, nil
}

func cloneTopMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func dedupeStrings(groups ...[]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, g := range groups {
		for _, s := range g {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func verifyLegacyReport(target string) error {
	raw, err := evidence.LegacyIndexBytes(target)
	if err != nil {
		return err
	}
	if raw == nil {
		idxPath, err := evidence.LocalFile(target, "index.json")
		if err != nil {
			return err
		}
		if raw, err = os.ReadFile(idxPath); err != nil {
			return err
		}
	}
	if !utf8.Valid(raw) {
		return evidence.NewEvidenceError("invalid_json_evidence")
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return evidence.NewEvidenceError("invalid_json_evidence")
	}
	saved, ok := parsed.(map[string]any)
	verVal, okVer := strictIntAny(saved["report_format_version"])
	if !ok || !okVer {
		return evidence.NewEvidenceError("invalid_artifact_version")
	}
	return &evidence.UnsupportedFormatError{
		Artifact: "report", SavedVersion: verVal, SupportedVersions: []int{}, Message: "unsupported_format",
	}
}

func verifyPlanArtifact(target string, isFile bool) int {
	planPath := target
	if !isFile {
		var err error
		if planPath, err = evidence.LocalFile(target, "plan.json"); err != nil {
			return handleVerifyError(err, false)
		}
	}
	marker, err := evidence.ReadJSON(planPath)
	if err != nil {
		return handleVerifyError(err, false)
	}
	if obj, ok := marker.(map[string]any); ok {
		if def, _ := obj["definition"].(string); strings.HasPrefix(def, "engine_fit_plan.") {
			doc, lErr := reporting.LoadEngineFitPlan(planPath)
			if lErr != nil {
				return handleVerifyError(lErr, false)
			}
			return emitResult(exitOK, commandResult{
				Command: "verify", Status: "validated", Completeness: "complete", Limitations: []string{},
				Details: map[string]any{
					"integrity": "frozen_document", "semantic_validation": true,
					"plan": doc["plan_id"], "artifact_type": "plan",
				},
			})
		}
	}
	return verifyPlanTarget(target, isFile)
}

func verifyPublicArtifact(ctx context.Context, target, sourceRun string, loadedCfg map[string]any) int {
	var srcDetails map[string]any
	var srcLimits []string
	if sourceRun != "" || loadedCfg == nil {
		details, err := reporting.VerifyPublicPackage(ctx, target, sourceRun)
		if err != nil {
			return handleVerifyError(err, false)
		}
		if loadedCfg == nil {
			out := cloneTopMap(details)
			out["artifact_type"] = "public"
			return emitResult(exitOK, commandResult{
				Command: "verify", Status: "verified", Completeness: "complete",
				Limitations: reporting.PublicLimits(), Details: out,
			})
		}
		srcDetails, srcLimits = details, reporting.PublicLimits()
	}
	cfgDetails, matched, cfgLimits, err := reporting.CheckPublicConfig(ctx, target, loadedCfg)
	if err != nil {
		return handleVerifyError(err, false)
	}
	code, status := exitIncomplete, "mismatch"
	if matched {
		code, status = exitOK, "matched"
	}
	details := cloneTopMap(srcDetails)
	for k, v := range cfgDetails {
		details[k] = v
	}
	details["artifact_type"] = "public"
	return emitResult(code, commandResult{
		Command: "verify", Status: status, Completeness: "incomplete",
		Limitations: dedupeStrings(srcLimits, cfgLimits), Details: details,
	})
}

func runReport(args []string) int {
	if hasHelpFlag(args) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard report --runs <path...> --out <dir>")
		return exitOK
	}
	var runs []string
	var outDir string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--runs":
			i++
			start := len(runs)
			for i < len(args) && !strings.HasPrefix(args[i], "--") {
				runs = append(runs, args[i])
				i++
			}
			i--
			if len(runs) == start {
				return emitArgumentError("report", "--runs requires at least one path")
			}
		case strings.HasPrefix(args[i], "--runs="):
			val := strings.TrimPrefix(args[i], "--runs=")
			if strings.TrimSpace(val) == "" {
				return emitArgumentError("report", "--runs requires a non-empty path")
			}
			runs = append(runs, val)
		case args[i] == "--out":
			if i+1 >= len(args) {
				return emitArgumentError("report", "--out requires a directory path")
			}
			i++
			outDir = args[i]
		case strings.HasPrefix(args[i], "--out="):
			outDir = strings.TrimPrefix(args[i], "--out=")
		default:
			return emitArgumentError("report", "unexpected argument: "+args[i])
		}
	}
	if len(runs) == 0 {
		return emitArgumentError("report", "--runs is required")
	}
	outPath := canonicalPath(outDir)
	if outPath == "" {
		return emitArgumentError("report", "--out is required")
	}
	resolvedRuns := make([]string, len(runs))
	for i, r := range runs {
		resolvedRuns[i] = canonicalPath(r)
	}
	res, err := reporting.WriteStudioReport(resolvedRuns, outPath)
	if err != nil {
		return handleContractOrIOError("report", err)
	}
	return emitResult(exitOK, commandResult{
		Command:      "report",
		Status:       "generated",
		Completeness: "complete",
		EvidenceDir:  &outPath,
		Limitations:  res.Limitations,
		Details:      res.Details,
	})
}

func runRescore(args []string) int {
	fs := flag.NewFlagSet("rescore", flag.ContinueOnError)
	runPath := fs.String("run", "", "source run directory (required)")
	outDir := fs.String("out", "", "output directory (required)")
	scorerVer := fs.String("scorer", "", "scorer version: phase2.v1 | phase2.v2 | phase2.v3 (required)")
	reason := fs.String("reason", "", "rescore revision reason (required, 1..500 chars)")
	parentAnalysis := fs.String("parent-analysis", "", "optional parent analysis.json path")
	if code, ok := parseFlagSet(fs, "rescore", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("rescore", "unexpected positional arguments")
	}
	resolvedRun := canonicalPath(*runPath)
	resolvedOut := canonicalPath(*outDir)
	if resolvedRun == "" || resolvedOut == "" || strings.TrimSpace(*scorerVer) == "" || *reason == "" {
		return emitArgumentError("rescore", "--run, --out, --scorer, and --reason are required")
	}
	resolvedParent := canonicalPath(*parentAnalysis)
	analysisDoc, err := reporting.WriteRescore(
		resolvedRun, resolvedOut, strings.TrimSpace(*scorerVer), *reason, resolvedParent,
		strings.TrimPrefix(strings.TrimSpace(version), "v"),
	)
	if err != nil {
		return handleContractOrIOError("rescore", err)
	}
	limits := stringSliceFromAny(analysisDoc["limitations"])
	return emitResult(exitOK, commandResult{
		Command:      "rescore",
		Status:       "rescored",
		Completeness: "complete",
		EvidenceDir:  &resolvedOut,
		Limitations:  limits,
		Details: map[string]any{
			"analysis_id":        analysisDoc["analysis_id"],
			"parent_analysis_id": analysisDoc["parent_analysis_id"],
		},
	})
}

func runExport(args []string) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	runPath := fs.String("run", "", "source run directory")
	analysisPath := fs.String("analysis", "", "existing analysis.json path")
	outDir := fs.String("out", "", "output directory (required)")
	if code, ok := parseFlagSet(fs, "export", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("export", "unexpected positional arguments")
	}
	resolvedRun := canonicalPath(*runPath)
	resolvedAnalysis := canonicalPath(*analysisPath)
	resolvedOut := canonicalPath(*outDir)
	if (resolvedRun == "") == (resolvedAnalysis == "") {
		return emitArgumentError("export", "specify exactly one of --run or --analysis")
	}
	if resolvedOut == "" {
		return emitArgumentError("export", "--out is required")
	}
	details, err := reporting.WriteExport(
		resolvedRun, resolvedAnalysis, resolvedOut,
		strings.TrimPrefix(strings.TrimSpace(version), "v"),
	)
	if err != nil {
		return handleContractOrIOError("export", err)
	}
	return emitResult(exitOK, commandResult{
		Command:      "export",
		Status:       "exported",
		Completeness: "complete",
		EvidenceDir:  &resolvedOut,
		Limitations:  stringSliceFromAny(details["limitations"]),
		Details:      details,
	})
}

func stringSliceFromAny(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		if ss, ok := v.([]string); ok && ss != nil {
			return ss
		}
		return []string{}
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
