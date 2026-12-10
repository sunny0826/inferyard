package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/analysis"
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
	remaps, err := parseSourceRoots(sourceRoots)
	if err != nil {
		return emitArgumentError("verify", err.Error())
	}
	srcRun := canonicalPath(*sourceRun)
	return dispatchVerify(target, srcRun, remaps)
}

func parseSourceRoots(values []string) ([][2]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make([][2]string, 0, len(values))
	for _, raw := range values {
		oldRoot, newRoot, ok := strings.Cut(raw, "=")
		if !ok || strings.TrimSpace(oldRoot) == "" || strings.TrimSpace(newRoot) == "" {
			return nil, fmt.Errorf("invalid --source-root %q: expected OLD=NEW", raw)
		}
		out = append(out, [2]string{oldRoot, newRoot})
	}
	return out, nil
}

func dispatchVerify(target, sourceRun string, remaps [][2]string) int {
	info, err := os.Stat(target)
	if err != nil {
		return emitIOError("verify", err)
	}
	if !info.IsDir() {
		if filepath.Base(target) == "studio.json" {
			return handleContractOrIOError("verify", evidence.NewEvidenceError("studio_report_not_verifiable"))
		}
		return emitBlocked("verify", "path", "unsupported verification target")
	}
	has := func(name string) bool {
		st, statErr := os.Stat(filepath.Join(target, name))
		return statErr == nil && !st.IsDir()
	}
	if has("studio.json") {
		return handleContractOrIOError("verify", evidence.NewEvidenceError("studio_report_not_verifiable"))
	}
	if sourceRun != "" {
		return emitBlocked("verify", "verify.source_run", "only public artifacts accept source run")
	}
	if len(remaps) > 0 {
		return emitBlocked("verify", "verify.source_root", "only comparison/engine-comparison accept source roots")
	}
	if has("rescore.json") {
		details, vErr := reporting.VerifyRescore(target, sourceRun, remaps)
		if vErr != nil {
			return handleContractOrIOError("verify", vErr)
		}
		details["artifact_type"] = "rescore"
		return emitOK("verify", "verified", details)
	}
	if has("export.json") {
		details, vErr := reporting.VerifyExport(target, sourceRun, remaps)
		if vErr != nil {
			return handleContractOrIOError("verify", vErr)
		}
		details["artifact_type"] = "export"
		return emitOK("verify", "verified", details)
	}
	isRun, invErr := evidence.HasRunInventory(target)
	if invErr != nil {
		return handleContractOrIOError("verify", invErr)
	}
	if isRun {
		res, vErr := analysis.VerifyRun(target)
		if vErr != nil {
			return handleContractOrIOError("verify", vErr)
		}
		return emitResult(res.ExitCode, commandResult{
			Command:      "verify",
			Status:       res.Status,
			Completeness: res.Completeness,
			Limitations:  res.Limitations,
			Details:      res.Details,
		})
	}
	if has("index.json") || has("report.html") {
		return handleContractOrIOError("verify", &evidence.UnsupportedFormatError{
			Artifact:          "report",
			SavedVersion:      "legacy",
			SupportedVersions: []int{evidence.SchemaVersion},
			Message:           "legacy presentation artifact is unsupported",
		})
	}
	return emitBlocked("verify", "path", "unrecognized artifact directory")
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
