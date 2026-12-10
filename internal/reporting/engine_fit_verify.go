package reporting

import (
	"context"
	"errors"
	"os"

	"inferyard/internal/evidence"
)

// EngineFitVerifyResult captures the exit code, status, completeness, resolved evidence directory,
// and structured details payload produced by engine-fit artifact verification.
type EngineFitVerifyResult struct {
	ExitCode     int
	Status       string
	Completeness string
	EvidenceDir  string
	Details      map[string]any
}

type efVerifiedRunData struct {
	plan     map[string]any
	run      map[string]any
	requests []map[string]any
	manifest map[string]any
}

type efVerifyOutcome struct {
	kind       string
	sealed     bool
	run        map[string]any
	requests   []map[string]any
	comparison map[string]any
	manifest   map[string]any
}

// VerifyEngineFit performs full offline verification of an engine-fit run, checkpoint/unsealed run,
// or portable comparison directory, matching cli/src/inferyard/reporting/engine_fit.py:verify and
// cli/src/inferyard/application/engine_fit.py (engine-fit verify).
func VerifyEngineFit(ctx context.Context, path string) (*EngineFitVerifyResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := efRequireDirectory(path)
	if err != nil {
		return nil, err
	}
	evidenceDir, err := evidence.ResolvePath(root)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_unsafe_directory")
	}
	outcome, err := efVerifyDir(ctx, root)
	if err != nil {
		return nil, err
	}
	sealed := outcome.sealed
	exitCode, status, integrity := 3, "partial", "unsealed"
	if sealed {
		exitCode, status, integrity = 0, "verified", "sealed"
	}
	completeness := "complete"
	details := map[string]any{
		"kind":                outcome.kind,
		"integrity":           integrity,
		"sealed":              sealed,
		"verified":            sealed,
		"semantic_validation": true,
		"bytes_verified":      sealed,
		"sources_verified":    sealed,
		"semantic_verified":   true,
	}
	if outcome.run != nil {
		completeness, _ = outcome.run["completeness"].(string)
		details["execution_completeness"] = completeness
		details["stop_reason"] = outcome.run["stop_reason"]
		reqs := outcome.requests
		if reqs == nil {
			reqs = []map[string]any{}
		}
		details["requests"] = reqs
		details["run"] = outcome.run
	}
	return &EngineFitVerifyResult{
		ExitCode:     exitCode,
		Status:       status,
		Completeness: completeness,
		EvidenceDir:  evidenceDir,
		Details:      details,
	}, nil
}

func efVerifyDir(ctx context.Context, root string) (*efVerifyOutcome, error) {
	present, err := efManifestPresent(ctx, root)
	if err != nil {
		return nil, err
	}
	if !present {
		return efReadPartial(ctx, root)
	}
	manifest, blobs, err := efLoadManifest(ctx, root)
	if err != nil {
		return nil, err
	}
	var (
		outcome *efVerifyOutcome
		sources []map[string]any
	)
	if manifest["kind"] == "run" {
		data, _, err := efVerifiedRun(ctx, root, true, manifest, blobs)
		if err != nil {
			return nil, err
		}
		outcome = &efVerifyOutcome{
			kind:     "engine_fit_run",
			sealed:   true,
			run:      data.run,
			requests: data.requests,
			manifest: data.manifest,
		}
	} else {
		var comp map[string]any
		comp, sources, err = efVerifiedComparison(ctx, root, manifest, blobs)
		if err != nil {
			return nil, err
		}
		outcome = &efVerifyOutcome{
			kind:       "engine_fit_comparison",
			sealed:     true,
			comparison: comp,
			manifest:   manifest,
		}
	}
	// Version gate runs ONLY AFTER all hashes, semantics, and comparison rebuilds pass.
	participants := make([]map[string]any, 0, 1+len(sources))
	participants = append(participants, manifest)
	participants = append(participants, sources...)
	for _, p := range participants {
		if p["definition"] == efLegacyV2ManifestDef {
			return nil, &evidence.UnsupportedFormatError{
				Artifact:        "engine-fit manifest",
				SavedVersion:    efLegacyV2ManifestDef,
				SupportedLabels: []string{efManifestDef},
				Message:         "unsupported_format",
			}
		}
	}
	return outcome, nil
}

func efReadPartial(ctx context.Context, root string) (*efVerifyOutcome, error) {
	present, err := efManifestPresent(ctx, root)
	if err != nil {
		return nil, err
	}
	if err := efRequire(!present, "partial_has_manifest"); err != nil {
		return nil, err
	}
	planRaw, err := efReadEntry(ctx, root, "plan.json")
	if err != nil {
		return nil, err
	}
	planDecoded, err := efDecodeJSONBytes(planRaw)
	if err != nil {
		return nil, err
	}
	planObj, ok := planDecoded.(map[string]any)
	if !ok || planObj == nil {
		return nil, efContractErr("plan")
	}
	plan, err := ValidateEngineFitPlan(planObj)
	if err != nil {
		return nil, err
	}
	rowsRaw, err := efReadEntry(ctx, root, "requests.json")
	if err != nil {
		return nil, err
	}
	rowsDecoded, err := efDecodeJSONBytes(rowsRaw)
	if err != nil {
		return nil, err
	}
	rows, err := efRequirePartialRows(rowsDecoded)
	if err != nil {
		return nil, err
	}
	var run map[string]any
	ckptPath := evidence.JoinRaw(root, "checkpoint.json")
	if _, statErr := os.Stat(ckptPath); statErr == nil {
		ckptRaw, err := efReadEntry(ctx, root, "checkpoint.json")
		if err != nil {
			return nil, err
		}
		ckptDecoded, err := efDecodeJSONBytes(ckptRaw)
		if err != nil {
			return nil, err
		}
		ckpt, err := efRequireFields(ckptDecoded, []string{"definition", "run"}, "checkpoint_fields")
		if err != nil {
			return nil, err
		}
		if err := efRequire(ckpt["definition"] == efCheckpointDef, "checkpoint_definition"); err != nil {
			return nil, err
		}
		if err := efValidateRun(plan, ckpt["run"], efRequestRows(plan)); err != nil {
			return nil, err
		}
		baseRun := ckpt["run"].(map[string]any)
		if err := efRequire(baseRun["completeness"] == "incomplete" && baseRun["stop_reason"] == "run_in_progress", "checkpoint_state"); err != nil {
			return nil, err
		}
		run = make(map[string]any, len(baseRun))
		for k, v := range baseRun {
			run[k] = v
		}
		run["counts"] = efRequestCounts(rows)
		run["stop_reason"] = "interrupted_checkpoint"
	} else {
		runRaw, err := efReadEntry(ctx, root, "run.json")
		if err != nil {
			return nil, err
		}
		runDecoded, err := efDecodeJSONBytes(runRaw)
		if err != nil {
			return nil, err
		}
		if err := efValidateRun(plan, runDecoded, rows); err != nil {
			return nil, err
		}
		run = runDecoded.(map[string]any)
		return &efVerifyOutcome{kind: "engine_fit_run", sealed: false, run: run, requests: rows}, nil
	}
	if err := efValidateRun(plan, run, rows); err != nil {
		return nil, err
	}
	return &efVerifyOutcome{kind: "engine_fit_run", sealed: false, run: run, requests: rows}, nil
}

func efRequirePartialRows(decoded any) ([]map[string]any, error) {
	items, ok := decoded.([]any)
	if !ok {
		return nil, evidence.NewEvidenceError("engine_fit_checkpoint_rows")
	}
	rows := make([]map[string]any, len(items))
	for i, item := range items {
		m, okM := item.(map[string]any)
		if !okM || m == nil {
			return nil, evidence.NewEvidenceError("engine_fit_checkpoint_rows")
		}
		if _, okSt := m["status"].(string); !okSt {
			return nil, evidence.NewEvidenceError("engine_fit_checkpoint_rows")
		}
		rows[i] = m
	}
	return rows, nil
}

func efVerifiedRun(
	ctx context.Context,
	path string,
	allowLegacy bool,
	manifest map[string]any,
	blobs map[string][]byte,
) (*efVerifiedRunData, map[string][]byte, error) {
	root, err := efRequireDirectory(path)
	if err != nil {
		return nil, nil, err
	}
	if manifest == nil {
		manifest, blobs, err = efLoadManifest(ctx, root)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := efRequire(manifest["kind"] == "run", "run_required"); err != nil {
		return nil, nil, err
	}
	planDecoded, err := efDecodeJSONBytes(blobs["plan.json"])
	if err != nil {
		return nil, nil, err
	}
	planObj, ok := planDecoded.(map[string]any)
	if !ok || planObj == nil {
		return nil, nil, evidence.NewEvidenceError("engine_fit_invalid_plan_evidence")
	}
	plan, err := ValidateEngineFitPlan(planObj)
	if err != nil {
		var ce *evidence.ContractError
		if errors.As(err, &ce) {
			return nil, nil, evidence.NewEvidenceError("engine_fit_invalid_plan_evidence")
		}
		return nil, nil, err
	}
	runDecoded, err := efDecodeJSONBytes(blobs["run.json"])
	if err != nil {
		return nil, nil, err
	}
	rowsDecoded, err := efDecodeJSONBytes(blobs["requests.json"])
	if err != nil {
		return nil, nil, err
	}
	if err := efValidateRun(plan, runDecoded, rowsDecoded); err != nil {
		return nil, nil, err
	}
	if manifest["definition"] == efLegacyV2ManifestDef && !allowLegacy {
		return nil, nil, &evidence.UnsupportedFormatError{
			Artifact:        "engine-fit manifest",
			SavedVersion:    efLegacyV2ManifestDef,
			SupportedLabels: []string{efManifestDef},
			Message:         "unsupported_format",
		}
	}
	rows, _ := sliceOfAnyMaps(rowsDecoded)
	return &efVerifiedRunData{
		plan: plan, run: runDecoded.(map[string]any), requests: rows, manifest: manifest,
	}, blobs, nil
}
