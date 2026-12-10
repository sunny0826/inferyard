package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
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
	srcRun := canonicalPath(*sourceRun)
	return dispatchVerify(target, srcRun, []string(sourceRoots))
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

var verifyMarkers = map[string][]string{
	"overhead":          {"result.json"},
	"repeat":            {"repetition-summary.json"},
	"rescore":           {"rescore.json", "parent-analysis.json", "parent-lineage.json"},
	"export":            {"export.json"},
	"public":            {"candidate.json", "redactions.json", "REPRODUCE.md"},
	"legacy-report":     {"index.json"},
	"comparison":        {"comparison.json"},
	"engine-comparison": {"engine-comparison.json"},
	"extension":         {"packet.json"},
}

func readMarkerObject(root, name string) (map[string]any, error) {
	path, err := evidence.LocalFile(root, name)
	if err != nil {
		return nil, err
	}
	val, err := evidence.ReadJSON(path)
	if err != nil {
		return nil, err
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, evidence.NewEvidenceError("invalid_artifact_marker")
	}
	return obj, nil
}

func identifyVerifyArtifact(target string) (map[string]bool, bool, error) {
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, evidence.NewEvidenceError("verify_requires_artifact_directory")
		}
		return nil, false, evidence.NewEvidenceError("unreadable_verify_artifact")
	}
	if info.Mode().IsRegular() {
		return map[string]bool{"plan": true}, true, nil
	}
	if !info.IsDir() {
		return nil, false, evidence.NewEvidenceError("verify_requires_artifact_directory")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, false, evidence.NewEvidenceError("unreadable_verify_artifact")
	}
	names := make(map[string]bool, len(entries))
	for _, ent := range entries {
		names[ent.Name()] = true
	}
	if names["studio.json"] {
		if len(names) != 1 {
			return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
		}
		return map[string]bool{"studio-report": true}, false, nil
	}
	found := map[string]bool{}
	for kind, markers := range verifyMarkers {
		for _, m := range markers {
			if names[m] {
				found[kind] = true
				break
			}
		}
	}
	fit := names["checkpoint.json"]
	var manifest map[string]any
	if names["manifest.json"] {
		manifest, err = readMarkerObject(target, "manifest.json")
		if err != nil {
			return nil, false, err
		}
		if def, _ := manifest["definition"].(string); strings.HasPrefix(def, "engine_fit_manifest.") {
			fit = true
		}
		if _, ok := manifest["evidence_layout_version"]; ok {
			found["run"] = true
		}
	}
	if names["inputs.json"] {
		found["run"] = true
	}
	if names["run.json"] {
		runDoc, err := readMarkerObject(target, "run.json")
		if err != nil {
			return nil, false, err
		}
		if kind, _ := runDoc["kind"].(string); strings.HasPrefix(kind, "extension_packet.") {
			found["extension"] = true
		} else if def, _ := runDoc["definition"].(string); strings.HasPrefix(def, "engine_fit_run.") {
			fit = true
		} else {
			found["run"] = true
		}
	}
	if fit {
		if names["index.json"] {
			return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
		}
		for k := range found {
			if k != "comparison" {
				return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
			}
		}
		return map[string]bool{"engine-fit": true}, false, nil
	}
	if manifest != nil {
		if policy, ok := manifest["policy"].(string); ok && strings.HasPrefix(policy, "public-summary.") {
			found["public"] = true
		}
	}
	if names["report.html"] && !found["extension"] && !found["engine-comparison"] {
		found["legacy-report"] = true
	}
	if names["batch.json"] {
		found["batch"] = true
	}
	if names["plan.json"] && !found["repeat"] && !found["extension"] && !found["run"] && !found["batch"] {
		found["plan"] = true
	}
	if names["analysis.json"] && !found["rescore"] && !found["export"] {
		return nil, false, evidence.NewEvidenceError("unsupported_verify_artifact")
	}
	if len(found) == 0 {
		return nil, false, evidence.NewEvidenceError("unsupported_verify_artifact")
	}
	if len(found) > 1 && !(len(found) == 2 && found["comparison"] && found["legacy-report"]) {
		return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
	}
	return found, false, nil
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

func dispatchVerify(target, sourceRun string, rawSourceRoots []string) int {
	kinds, isFile, err := identifyVerifyArtifact(target)
	if err != nil {
		return handleContractOrIOError("verify", err)
	}
	if !kinds["public"] && sourceRun != "" {
		return emitBlocked("verify", "verify.source_run", "only public artifacts accept source run")
	}
	if len(rawSourceRoots) > 0 && !acceptsSourceRoots(kinds) {
		return emitBlocked("verify", "verify.source_root", "only comparison/engine-comparison accept source roots")
	}
	remaps, err := parseSourceRoots(rawSourceRoots)
	if err != nil {
		return emitBlocked("verify", "source_root", err.Error())
	}
	switch {
	case kinds["studio-report"]:
		return handleVerifyError(evidence.NewEvidenceError("studio_report_not_verifiable"), len(remaps) > 0)
	case kinds["plan"]:
		return verifyPlanTarget(target, isFile)
	case kinds["batch"]:
		return verifyBatchTarget(target)
	case kinds["run"]:
		res, vErr := analysis.VerifyRun(target)
		if vErr != nil {
			return handleVerifyError(vErr, len(remaps) > 0)
		}
		return emitResult(res.ExitCode, commandResult{
			Command: "verify", Status: res.Status, Completeness: res.Completeness,
			Limitations: res.Limitations, Details: res.Details,
		})
	case kinds["rescore"]:
		details, vErr := reporting.VerifyRescore(target, sourceRun, remaps)
		if vErr != nil {
			return handleVerifyError(vErr, len(remaps) > 0)
		}
		details["artifact_type"] = "rescore"
		return emitOK("verify", "verified", details)
	case kinds["export"]:
		details, vErr := reporting.VerifyExport(target, sourceRun, remaps)
		if vErr != nil {
			return handleVerifyError(vErr, len(remaps) > 0)
		}
		details["artifact_type"] = "export"
		return emitOK("verify", "verified", details)
	case kinds["legacy-report"] && !kinds["comparison"]:
		return handleVerifyError(&evidence.UnsupportedFormatError{
			Artifact: "report", SavedVersion: "legacy",
			SupportedVersions: []int{evidence.SchemaVersion},
			Message:           "legacy presentation artifact is unsupported",
		}, false)
	default:
		return handleVerifyError(evidence.NewEvidenceError("unsupported_verify_artifact"), false)
	}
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
