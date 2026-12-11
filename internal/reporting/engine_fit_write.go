package reporting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// EngineFitExecution holds the structured CLI-compatible envelope for engine-fit compare/verify.
type EngineFitExecution struct {
	ExitCode     int
	Status       string
	Completeness string
	EvidenceDir  string
	Limitations  []string
	Details      map[string]any
	Stderr       string
}

// EngineFitRequestRows returns the frozen initial request rows for plan.
func EngineFitRequestRows(plan map[string]any) []map[string]any {
	return efRequestRows(plan)
}

// EngineFitRequestCounts returns status counts matching analysis/engine_fit_artifacts.py:request_counts.
func EngineFitRequestCounts(rows []map[string]any) map[string]any {
	return efRequestCounts(rows)
}

// EngineFitManifestDoc builds an engine_fit_manifest.v3 document for blobs and kind ("run" or "comparison").
func EngineFitManifestDoc(blobs map[string][]byte, kind string) map[string]any {
	files := make(map[string]any, len(blobs))
	for name, content := range blobs {
		files[name] = evidence.SHA256Bytes(content)
	}
	return map[string]any{
		"schema_version": evidence.SchemaVersion,
		"definition":     efManifestDef,
		"kind":           kind,
		"files":          files,
	}
}

// WriteEngineFitCheckpoint validates and writes checkpoint.json before request execution,
// matching cli/src/inferyard/analysis/engine_fit_artifacts.py:write_checkpoint.
func WriteEngineFitCheckpoint(root string, plan, run map[string]any, rows []map[string]any) error {
	initial := deepCopyMap(run)
	initial["counts"] = efRequestCounts(rows)
	initial["stop_reason"] = "run_in_progress"
	if err := efValidateRun(plan, initial, rows); err != nil {
		return err
	}
	raw, err := canonicaljson.MarshalCompact(map[string]any{
		"definition": efCheckpointDef,
		"run":        initial,
	})
	if err != nil {
		return evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	return evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(root, "checkpoint.json"), raw, false)
}

// SealEngineFitRun validates and atomically publishes plan.json, run.json, requests.json,
// and manifest.json last, never replacing an existing seal.
func SealEngineFitRun(outDir string, plan, run map[string]any, rows []map[string]any) error {
	root, err := efRequireDirectory(outDir)
	if err != nil {
		return err
	}
	manifestPath := evidence.JoinRaw(root, "manifest.json")
	if _, err := os.Lstat(manifestPath); err == nil {
		return evidence.NewEvidenceError("engine_fit_already_sealed")
	} else if !errors.Is(err, os.ErrNotExist) {
		return evidence.NewEvidenceError("engine_fit_unsafe_file")
	}
	if _, err := efEntryPath(root, "manifest.json"); err != nil {
		return err
	}
	if _, err := ValidateEngineFitPlan(plan); err != nil {
		return err
	}
	if err := efValidateRun(plan, run, rows); err != nil {
		return err
	}
	planBytes, err := canonicaljson.MarshalCompact(plan)
	if err != nil {
		return evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	runBytes, err := canonicaljson.MarshalCompact(run)
	if err != nil {
		return evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	rowsBytes, err := canonicaljson.MarshalCompact(rows)
	if err != nil {
		return evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	blobs := map[string][]byte{
		"plan.json":     planBytes,
		"run.json":      runBytes,
		"requests.json": rowsBytes,
	}
	for _, name := range efRunFiles {
		if _, err := efEntryPath(root, name); err != nil {
			return err
		}
	}
	for _, name := range efRunFiles {
		if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(root, name), blobs[name], true); err != nil {
			return err
		}
	}
	manifestBytes, err := canonicaljson.MarshalCompact(EngineFitManifestDoc(blobs, "run"))
	if err != nil {
		return evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	return evidence.AtomicBytesWithOverwrite(manifestPath, manifestBytes, false)
}

// WriteEngineFitComparison verifies two sealed engine-fit runs, copies their verified bytes
// into a brand-new portable comparison bundle under outDir, and seals manifest.json last,
// matching cli/src/inferyard/reporting/engine_fit.py:compare.
func WriteEngineFitComparison(ctx context.Context, runPaths []string, outDir string) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := efRequire(len(runPaths) == 2, "comparison_run_count"); err != nil {
		return nil, err
	}
	if outDir == "" || strings.ContainsRune(outDir, 0) {
		return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
	}
	trimmedOut := efTrimTrailingSep(outDir)
	if _, err := os.Lstat(trimmedOut); err == nil {
		return nil, evidence.NewEvidenceError("engine_fit_output_exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, evidence.NewEvidenceError("engine_fit_output_exists")
	}
	resolvedOut, err := evidence.ResolvePath(outDir)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
	}
	for _, p := range runPaths {
		resolvedSrc, rErr := evidence.ResolvePath(p)
		if rErr != nil {
			return nil, evidence.NewEvidenceError("engine_fit_unsafe_directory")
		}
		if efPathIsRelativeTo(resolvedOut, resolvedSrc) {
			return nil, evidence.NewEvidenceError("engine_fit_output_inside_source")
		}
	}

	type verifiedSource struct {
		data  *efVerifiedRunData
		blobs map[string][]byte
	}
	sources := make([]verifiedSource, 0, 2)
	runs := make([]*efVerifiedRunData, 0, 2)
	hashes := make([]string, 0, 2)
	for _, p := range runPaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, blobs, err := efVerifiedRun(ctx, p, false, nil, nil)
		if err != nil {
			return nil, err
		}
		sources = append(sources, verifiedSource{data: data, blobs: blobs})
		runs = append(runs, data)
		hashes = append(hashes, evidence.SHA256Bytes(blobs["manifest.json"]))
	}

	result, err := efBuildComparison(runs, hashes)
	if err != nil {
		return nil, err
	}
	compBytes, err := canonicaljson.MarshalCompact(result)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	parentDir := filepath.Dir(resolvedOut)
	if parentDir != "" && parentDir != "." && parentDir != resolvedOut {
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
		}
	}
	if err := os.Mkdir(resolvedOut, 0o700); err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
	}
	sourcesDir := evidence.JoinRaw(resolvedOut, "sources")
	if err := os.Mkdir(sourcesDir, 0o700); err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
	}
	for i, src := range sources {
		destDir := evidence.JoinRaw(sourcesDir, strconv.Itoa(i))
		if err := os.Mkdir(destDir, 0o700); err != nil {
			return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
		}
		names := make([]string, 0, len(src.blobs))
		for name := range src.blobs {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(destDir, name), src.blobs[name], false); err != nil {
				return nil, evidence.NewEvidenceError("engine_fit_output_creation_failed")
			}
		}
	}
	compBlobs := map[string][]byte{"comparison.json": compBytes}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(resolvedOut, "comparison.json"), compBytes, false); err != nil {
		return nil, err
	}
	manifestBytes, err := canonicaljson.MarshalCompact(EngineFitManifestDoc(compBlobs, "comparison"))
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(resolvedOut, "manifest.json"), manifestBytes, false); err != nil {
		return nil, err
	}
	return result, nil
}

// ExecuteEngineFitCompare runs WriteEngineFitComparison and formats the structured CLI result,
// matching cli/src/inferyard/application/engine_fit.py (engine-fit compare).
func ExecuteEngineFitCompare(ctx context.Context, runPaths []string, outDir string) EngineFitExecution {
	data, err := WriteEngineFitComparison(ctx, runPaths, outDir)
	if err != nil {
		return mapEngineFitReportingError(err)
	}
	return EngineFitExecution{
		ExitCode:     0,
		Status:       "compared",
		Completeness: "complete",
		EvidenceDir:  outDir,
		Limitations:  []string{},
		Details:      data,
	}
}

// ExecuteEngineFitVerify runs VerifyEngineFit and formats the exact status/details/exit-code
// contract matching cli/src/inferyard/application/engine_fit.py (engine-fit verify).
func ExecuteEngineFitVerify(ctx context.Context, path string) EngineFitExecution {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := VerifyEngineFit(ctx, path)
	if err != nil {
		return mapEngineFitReportingError(err)
	}
	return EngineFitExecution{
		ExitCode:     res.ExitCode,
		Status:       res.Status,
		Completeness: res.Completeness,
		EvidenceDir:  res.EvidenceDir,
		Limitations:  []string{},
		Details:      res.Details,
	}
}

func efPathIsRelativeTo(target, base string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func mapEngineFitReportingError(err error) EngineFitExecution {
	if errors.Is(err, context.Canceled) {
		return EngineFitExecution{
			ExitCode:     130,
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
			Details:      map[string]any{},
			Stderr:       "cancelled\n",
		}
	}
	var ufe *evidence.UnsupportedFormatError
	if errors.As(err, &ufe) {
		var supported any = ufe.SupportedVersions
		if len(ufe.SupportedLabels) > 0 {
			supported = ufe.SupportedLabels
		}
		return EngineFitExecution{
			ExitCode:     2,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"unsupported_format"},
			Details: map[string]any{
				"artifact":           ufe.Artifact,
				"saved_version":      ufe.SavedVersion,
				"supported_versions": supported,
			},
			Stderr: "unsupported_format; use the original project for historical data\n",
		}
	}
	var ce *evidence.ContractError
	if errors.As(err, &ce) {
		return EngineFitExecution{
			ExitCode:     2,
			Status:       "blocked",
			Completeness: "incomplete",
			Limitations:  []string{"invalid_input"},
			Details:      map[string]any{"field": ce.Field, "reason": ce.Reason},
			Stderr:       ce.Error() + "\n",
		}
	}
	var ev *evidence.EvidenceError
	if errors.As(err, &ev) {
		code := ev.Code
		if code == "" {
			code = "evidence_error"
		}
		return EngineFitExecution{
			ExitCode:     4,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{code},
			Details:      map[string]any{},
			Stderr:       "evidence integrity or storage error\n",
		}
	}
	return EngineFitExecution{
		ExitCode:     4,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"io_error"},
		Details:      map[string]any{},
		Stderr:       "local input/output error; check file accessibility\n",
	}
}
