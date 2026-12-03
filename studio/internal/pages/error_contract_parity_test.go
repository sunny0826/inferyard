package pages

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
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

// Ledger-only degradation tags are recorded in evidence/limitations for auditability
// and intentionally suppressed from primary user-facing error headlines.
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

	errCodes := map[string]struct{}{}
	conflictReasons := map[string]struct{}{}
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
		restore := l10n.SetTestLocale(locale)
		for _, code := range sortedKeys(errCodes) {
			msg, ok := humanKnown(code)
			if !ok || isRawCodeLeak(msg, code) {
				restore()
				t.Fatalf("[%s] core.Err(%q) missing clean localized copy, got ok=%v msg=%q", locale, code, ok, msg)
			}
		}
		for _, reason := range sortedKeys(conflictReasons) {
			msg := conflictReasonLabel(reason)
			if isRawCodeLeak(msg, reason) {
				restore()
				t.Fatalf("[%s] core.Conflict(%q) missing clean localized copy, got %q", locale, reason, msg)
			}
		}
		restore()
	}
}

func TestCLIBoundaryErrorCodesHaveBilingualStudioTranslations(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	pyFiles := []string{
		filepath.Join(repoRoot, "cli", "src", "inferyard", "provisioning", "acquire_errors.py"),
		filepath.Join(repoRoot, "cli", "src", "inferyard", "matrix", "runner.py"),
		filepath.Join(repoRoot, "cli", "src", "inferyard", "matrix", "preflight.py"),
		filepath.Join(repoRoot, "cli", "src", "inferyard", "config", "serve_plan.py"),
		filepath.Join(repoRoot, "cli", "src", "inferyard", "node", "rpc.py"),
		filepath.Join(repoRoot, "cli", "src", "inferyard", "node", "service_supervisor.py"),
		filepath.Join(repoRoot, "cli", "src", "inferyard", "node", "diagnostics.py"),
	}
	localEnginesDir := filepath.Join(repoRoot, "cli", "src", "inferyard", "config", "local_engines")
	leEntries, err := os.ReadDir(localEnginesDir)
	if err != nil {
		t.Fatalf("read cli config/local_engines: %v", err)
	}
	for _, entry := range leEntries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".py") {
			pyFiles = append(pyFiles, filepath.Join(localEnginesDir, entry.Name()))
		}
	}

	cliCodes := map[string]struct{}{
		"unsupported_format": {},
		"invalid_input":      {},
		"preflight_blocked":  {},
		"evidence_error":     {},
		"io_error":           {},
		"cancelled":           {},
		"internal_error":      {},
		"tool_internal_error": {},
	}
	for _, path := range pyFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		src := string(raw)
		for _, m := range rePyErrorRaise.FindAllStringSubmatch(src, -1) {
			cliCodes[m[1]] = struct{}{}
		}
		base := filepath.Base(path)
		if base == "acquire_errors.py" || base == "preflight.py" {
			for _, m := range rePyReturnString.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
			}
		}
		if base == "service_supervisor.py" || base == "diagnostics.py" {
			for _, m := range rePyErrorKwarg.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
			}
			for _, m := range rePyRecordErrorAssign.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
				if m[2] != "" {
					cliCodes[m[2]] = struct{}{}
				}
			}
			for _, m := range rePyErrorFallback.FindAllStringSubmatch(src, -1) {
				cliCodes[m[1]] = struct{}{}
			}
		}
	}
	for _, must := range []string{"startup_timeout", "engine_exited", "engine_start_failed"} {
		if _, ok := cliCodes[must]; !ok {
			t.Fatalf("expected node service error code %q to be extracted from Python sources", must)
		}
	}

	for _, locale := range []string{"en", "zh-Hans"} {
		restore := l10n.SetTestLocale(locale)
		for _, code := range sortedKeys(cliCodes) {
			msg, ok := humanKnown(code)
			if !ok || isRawCodeLeak(msg, code) {
				restore()
				t.Fatalf("[%s] CLI boundary code %q missing clean Studio translation, got ok=%v msg=%q", locale, code, ok, msg)
			}
		}
		for _, ledgerTag := range suppressedLedgerLimitations {
			if _, ok := humanKnown(ledgerTag); ok {
				restore()
				t.Fatalf("[%s] ledger limitation %q must stay suppressed from humanKnown banner promotion", locale, ledgerTag)
			}
		}
		restore()
	}
}

func isRawCodeLeak(msg, code string) bool {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" || trimmed == code {
		return true
	}
	if strings.Contains(trimmed, "("+code+")") || strings.Contains(trimmed, "（"+code+"）") {
		return true
	}
	return strings.Contains(code, "_") && strings.Contains(trimmed, code)
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
