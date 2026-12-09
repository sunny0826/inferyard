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
	rePyErrorRaise        = regexp.MustCompile(`(?:PreparationError|MatrixBlocked|PreflightError|RPCError)\(\s*"([a-z0-9_]+)"`)
	rePyReturnString      = regexp.MustCompile(`return\s+"([a-z0-9_]+)"`)
	rePyErrorKwarg        = regexp.MustCompile(`\berror="([a-z0-9_]+)"`)
	rePyRecordErrorAssign = regexp.MustCompile(`record\["error"\]\s*=\s*"([a-z0-9_]+)"(?:\s+if\s+[^\n]+?\s+else\s+"([a-z0-9_]+)")?`)
	rePyErrorFallback     = regexp.MustCompile(`\.get\("error"\)\s+or\s+"([a-z0-9_]+)"`)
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
	cliBase := filepath.Join("..", "..", "..", "cli", "src", "inferyard")
	pyFiles := []string{
		filepath.Join(cliBase, "provisioning", "preparation_io.py"),
		filepath.Join(cliBase, "matrix", "runner.py"),
		filepath.Join(cliBase, "matrix", "preflight.py"),
		filepath.Join(cliBase, "config", "serve_plan.py"),
		filepath.Join(cliBase, "node", "rpc_workers.py"),
		filepath.Join(cliBase, "node", "rpc_job_worker.py"),
		filepath.Join(cliBase, "node", "download_manager.py"),
		filepath.Join(cliBase, "node", "service_supervisor.py"),
		filepath.Join(cliBase, "node", "diagnostics.py"),
	}
	localEnginesDir := filepath.Join(cliBase, "config", "local_engines")
	leEntries, err := os.ReadDir(localEnginesDir)
	if err != nil {
		t.Fatalf("read cli config/local_engines: %v", err)
	}
	for _, entry := range leEntries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".py") {
			pyFiles = append(pyFiles, filepath.Join(localEnginesDir, entry.Name()))
		}
	}

	cliCodes := map[string]struct{}{}
	for _, seed := range []string{"unsupported_format", "invalid_input", "preflight_blocked", "evidence_error", "io_error", "cancelled", "internal_error", "tool_internal_error"} {
		cliCodes[seed] = struct{}{}
	}
	for _, path := range pyFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		src, base := string(raw), filepath.Base(path)
		for _, m := range rePyErrorRaise.FindAllStringSubmatch(src, -1) {
			cliCodes[m[1]] = struct{}{}
		}
		if base == "preparation_io.py" || base == "preflight.py" {
			for _, m := range rePyReturnString.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
			}
		}
		if base == "service_supervisor.py" || base == "diagnostics.py" {
			for _, re := range []*regexp.Regexp{rePyErrorKwarg, rePyErrorFallback} {
				for _, m := range re.FindAllStringSubmatch(src, -1) {
					cliCodes[m[1]] = struct{}{}
				}
			}
			for _, m := range rePyRecordErrorAssign.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
				if m[2] != "" {
					cliCodes[m[2]] = struct{}{}
				}
			}
		}
	}
	for _, must := range []string{"startup_timeout", "engine_exited", "engine_start_failed"} {
		if _, ok := cliCodes[must]; !ok {
			t.Fatalf("expected node service error code %q extracted from Python sources", must)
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
