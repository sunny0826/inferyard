package pages

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"inferyard/studio/internal/l10n"
)

var (
	reCoreErrLiteral      = regexp.MustCompile(`\bErr\("([a-z0-9_]+)"\)`)
	reCoreConflictLiteral = regexp.MustCompile(`\bConflict\("([a-z0-9_]+)"\)`)
	reGoPrepReason        = regexp.MustCompile(`PreparationError\{[^}]*Reason:\s*"([a-z0-9_]+)"`)
	reGoMatrixBlocked     = regexp.MustCompile(`MatrixBlockedError\{[^}]*Reason:\s*"([a-z0-9_]+)"`)
	reGoPreflightCode     = regexp.MustCompile(`PreflightError\{[^}]*Code:\s*"([a-z0-9_]+)"`)
	reGoRPCCode           = regexp.MustCompile(`RPCError\{[^}]*Code:\s*"([a-z0-9_]+)"`)
	reGoServiceErrorSet   = regexp.MustCompile(`(?:\.Error\s*=\s*|ServiceRecord\{[^}]*Error:\s*)"([a-z0-9_]+)"`)
)

var suppressedLedgerLimitations = []string{
	"run_not_finalized",
	"native_observation_degraded",
	"engine_internal_drain_unavailable",
	"effective_parameters_not_verified",
	"exact_template_budget_unavailable",
}

func TestStudioCoreErrorsAndConflictsHaveBilingualTranslations(t *testing.T) {
	coreDir := filepath.Join("..", "core")
	entries, err := os.ReadDir(coreDir)
	if err != nil {
		t.Fatalf("read studio/internal/core: %v", err)
	}
	errCodes, conflictReasons := map[string]struct{}{}, map[string]struct{}{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(coreDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(raw)
		for _, m := range reCoreErrLiteral.FindAllStringSubmatch(src, -1) {
			if m[1] != "conflict" {
				errCodes[m[1]] = struct{}{}
			}
		}
		for _, m := range reCoreConflictLiteral.FindAllStringSubmatch(src, -1) {
			conflictReasons[m[1]] = struct{}{}
		}
	}
	if len(errCodes) == 0 || len(conflictReasons) == 0 {
		t.Fatalf("expected non-empty core error/conflict sets, got %d errs, %d conflicts", len(errCodes), len(conflictReasons))
	}

	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(locale))
			for _, code := range slices.Sorted(maps.Keys(errCodes)) {
				if msg, ok := humanKnown(code); !ok || isRawCodeLeak(msg, code) {
					t.Fatalf("core.Err(%q) missing clean localized copy: ok=%v msg=%q", code, ok, msg)
				}
			}
			for _, reason := range slices.Sorted(maps.Keys(conflictReasons)) {
				if msg := conflictReasonLabel(reason); isRawCodeLeak(msg, reason) {
					t.Fatalf("core.Conflict(%q) missing clean localized copy: %q", reason, msg)
				}
			}
		})
	}
}

func TestCLIBoundaryErrorCodesHaveBilingualStudioTranslations(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	goFiles := []string{
		filepath.Join(repoRoot, "internal", "preparation", "candidate_io.go"),
		filepath.Join(repoRoot, "internal", "preparation", "serve_plan.go"),
		filepath.Join(repoRoot, "internal", "preparation", "serve_local.go"),
		filepath.Join(repoRoot, "internal", "preparation", "serve_params.go"),
		filepath.Join(repoRoot, "internal", "preparation", "serve_backend.go"),
		filepath.Join(repoRoot, "internal", "matrix", "lock_unix.go"),
		filepath.Join(repoRoot, "internal", "matrix", "lock_windows.go"),
		filepath.Join(repoRoot, "internal", "matrix", "runner.go"),
		filepath.Join(repoRoot, "internal", "matrix", "runner_state.go"),
		filepath.Join(repoRoot, "internal", "matrix", "runner_trials.go"),
		filepath.Join(repoRoot, "internal", "matrix", "preflight.go"),
		filepath.Join(repoRoot, "internal", "matrix", "supervisor.go"),
		filepath.Join(repoRoot, "internal", "matrix", "trial.go"),
		filepath.Join(repoRoot, "internal", "engines", "check.go"),
		filepath.Join(repoRoot, "internal", "engines", "startup_validate.go"),
		filepath.Join("..", "remotenode", "services.go"),
		filepath.Join("..", "remotenode", "service_lifecycle.go"),
		filepath.Join("..", "remotenode", "service_adopted.go"),
		filepath.Join("..", "remotenode", "job_temp_service.go"),
		filepath.Join("..", "remotenode", "jobs.go"),
		filepath.Join("..", "remotenode", "downloads.go"),
		filepath.Join("..", "remotenode", "download_worker.go"),
		filepath.Join("..", "remotenode", "asset_delete.go"),
		filepath.Join("..", "remotenode", "cleanup_guards.go"),
	}

	cliCodes := map[string]struct{}{}
	for _, seed := range []string{"unsupported_format", "invalid_input", "preflight_blocked", "evidence_error", "io_error", "cancelled", "internal_error", "tool_internal_error"} {
		cliCodes[seed] = struct{}{}
	}
	extractors := []*regexp.Regexp{
		reGoPrepReason,
		reGoMatrixBlocked,
		reGoPreflightCode,
		reGoRPCCode,
		reGoServiceErrorSet,
	}
	for _, path := range goFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		src := string(raw)
		for _, re := range extractors {
			for _, m := range re.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
			}
		}
	}
	for _, must := range []string{"startup_timeout", "engine_exited", "engine_start_failed", "matrix_already_running", "output_not_empty", "too_many_trials", "version_mismatch"} {
		if _, ok := cliCodes[must]; !ok {
			t.Fatalf("expected boundary error code %q extracted from Go control-plane sources", must)
		}
	}

	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(locale))
			for _, code := range slices.Sorted(maps.Keys(cliCodes)) {
				if msg, ok := humanKnown(code); !ok || isRawCodeLeak(msg, code) {
					t.Fatalf("CLI boundary code %q missing clean Studio translation: ok=%v msg=%q", code, ok, msg)
				}
			}
			for _, ledgerTag := range suppressedLedgerLimitations {
				if _, ok := humanKnown(ledgerTag); ok {
					t.Fatalf("ledger limitation %q must stay suppressed from humanKnown", ledgerTag)
				}
			}
		})
	}
}

func isRawCodeLeak(msg, code string) bool {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" || trimmed == code || strings.Contains(trimmed, "("+code+")") || strings.Contains(trimmed, "（"+code+"）") {
		return true
	}
	return strings.Contains(code, "_") && strings.Contains(trimmed, code)
}
