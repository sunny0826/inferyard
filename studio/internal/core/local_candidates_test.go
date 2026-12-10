package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	iyconfig "inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/studio/internal/inferyard"
)

func newNoCLICandidateService(t *testing.T, workspace string) *Service {
	t.Helper()
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	missingCLI := filepath.Join(workspace, "missing-inferyard-cli")
	mustWriteFile(t, settingsPath, []byte(fmt.Sprintf(`{"workspace_root": %q, "inferyard_path": %q}`, workspace, missingCLI)), 0o600)
	s := newTestService(t, Options{
		SettingsPath: settingsPath,
		Execute: func(_ context.Context, path string, args ...string) (inferyard.Execution, error) {
			panic(fmt.Sprintf("unexpected CLI subprocess execution: %s %v", path, args))
		},
	})
	return s
}

func TestDescribeCandidatePureGoWithoutCLIAndRespectsCancellation(t *testing.T) {
	workspace, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLICandidateService(t, workspace)

	legacyDir := filepath.Join(workspace, "candidates", "legacy")
	exe, err := os.Executable()
	must(t, err)
	writeLegacyCandidateConfig(t, legacyDir, exe, []string{"--host", "127.0.0.1", "--port", "48857"})
	legacyDesc, apiErr := s.DescribeCandidate(context.Background(), legacyDir)
	mustAPI(t, apiErr)
	if legacyDesc.Definition != "engine-description.v1" || legacyDesc.Adapter != inferyard.ContextSpeedAdapter || legacyDesc.Assets.Engine == nil {
		t.Fatalf("unexpected legacy description: %+v", legacyDesc)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.DescribeCandidate(canceledCtx, legacyDir); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled error, got %+v", err)
	}
	expiredCtx, expire := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expire()
	if _, err := s.DescribeCandidate(expiredCtx, legacyDir); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled on deadline exceeded, got %+v", err)
	}
}

func TestDescribeCandidateLocalCacheAndInvalidationWithoutCLI(t *testing.T) {
	if _, _, err := iyconfig.CheckFamilyPlatform("llama-cpp"); err != nil {
		t.Skipf("platform unsupported for llama-cpp: %v", err)
	}
	workspace, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLICandidateService(t, workspace)

	assets := prepareLocalQueueAssets(t, workspace, "llama-cpp")
	bundlePath := filepath.Join(workspace, "bundles", "zh-core.json")
	writeTestV3Bundle(t, bundlePath, "zh-core-v3")
	localPath := filepath.Join(workspace, "candidates", "local", "candidate.toml")
	body := fmt.Sprintf(
		localCandidateTOMLTemplate,
		assets.modelKind, assets.modelPath, assets.templatePath, assets.tplSHA,
		"llama-cpp", assets.backend, assets.runtimePath, assets.runtimeSHA,
		"", formatTOMLStringSlice([]string{"--host", "127.0.0.1", "--port", "48857"}), assets.workDir,
		"http://127.0.0.1:48857", bundlePath, filepath.Join(workspace, "results"),
	)
	mustWriteFile(t, localPath, []byte(body), 0o600)

	localDesc, apiErr := s.describeCandidateCached(context.Background(), localPath)
	mustAPI(t, apiErr)
	if localDesc.Definition != "local-engine-description.v2" || localDesc.Family != "llama-cpp" || localDesc.Bound || localDesc.Assets.Installation == nil {
		t.Fatalf("unexpected local description: %+v", localDesc)
	}
	s.caches.mu.Lock()
	_, cached := s.caches.candidates[localPath]
	s.caches.mu.Unlock()
	if !cached {
		t.Fatal("expected pure-Go describeCandidateCached to populate candidate cache without probe.Path")
	}

	boundBody := strings.Replace(body, "process_start_ticks = 1", "process_start_ticks = 1\nbinding_path = \"binding.json\"\nbinding_sha256 = \""+strings.Repeat("b", 64)+"\"", 1)
	mustWriteFile(t, localPath, []byte(boundBody), 0o600)
	boundDesc, apiErr := s.describeCandidateCached(context.Background(), localPath)
	mustAPI(t, apiErr)
	if !boundDesc.Bound {
		t.Fatalf("expected cache invalidation and bound=true after edit, got %+v", boundDesc)
	}
	candAssets, apiErr := s.CandidateAssets(localPath)
	mustAPI(t, apiErr)
	if candAssets.ModelPath != assets.modelPath || candAssets.InstallationSHA256 == "" {
		t.Fatalf("unexpected CandidateAssets: %+v", candAssets)
	}
}

func TestDescribeCandidateErrorsAndEviction(t *testing.T) {
	workspace, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLICandidateService(t, workspace)

	// Invalid credential arg produces cli_blocked + invalid_input without leaking secret.
	credDir := filepath.Join(workspace, "candidates", "cred")
	exe, err := os.Executable()
	must(t, err)
	writeLegacyCandidateConfig(t, credDir, exe, []string{"--host", "127.0.0.1", "--port", "48857", "--api-key=super-secret"})
	_, apiErr := s.DescribeCandidate(context.Background(), credDir)
	if apiErr == nil || apiErr.Code != "cli_blocked" || !slices.Equal(apiErr.Limitations, []string{"invalid_input"}) ||
		apiErr.Details["field"] == "" || apiErr.Details["reason"] == "" || strings.Contains(fmt.Sprint(apiErr.Details), "super-secret") {
		t.Fatalf("unexpected credential contract error: %+v", apiErr)
	}

	// Tampered installation.json triggers PreflightError -> cli_blocked + identity_hash_mismatch and evicts cache.
	if _, _, err := iyconfig.CheckFamilyPlatform("llama-cpp"); err == nil {
		assets := prepareLocalQueueAssets(t, workspace, "llama-cpp")
		bundlePath := filepath.Join(workspace, "bundles", "zh-core.json")
		writeTestV3Bundle(t, bundlePath, "zh-core-v3")
		localPath := filepath.Join(workspace, "candidates", "tampered", "candidate.toml")
		body := fmt.Sprintf(
			localCandidateTOMLTemplate,
			assets.modelKind, assets.modelPath, assets.templatePath, assets.tplSHA,
			"llama-cpp", assets.backend, assets.runtimePath, assets.runtimeSHA,
			"", formatTOMLStringSlice([]string{"--host", "127.0.0.1", "--port", "48857"}), assets.workDir,
			"http://127.0.0.1:48857", bundlePath, filepath.Join(workspace, "results"),
		)
		mustWriteFile(t, localPath, []byte(body), 0o600)
		_, firstErr := s.DescribeCandidate(context.Background(), localPath)
		mustAPI(t, firstErr)

		mustWriteFile(t, assets.runtimePath, []byte(`{"tampered":true}`), 0o600)
		_, tamperErr := s.DescribeCandidate(context.Background(), localPath)
		if tamperErr == nil || tamperErr.Code != "cli_blocked" || !slices.Equal(tamperErr.Limitations, []string{"identity_hash_mismatch"}) {
			t.Fatalf("expected cli_blocked/identity_hash_mismatch, got %+v", tamperErr)
		}
		s.caches.mu.Lock()
		_, stillCached := s.caches.candidates[localPath]
		s.caches.mu.Unlock()
		if stillCached {
			t.Fatal("expected failed DescribeCandidate to evict cached entry")
		}
	}
}

func TestClassifyCandidateDescribeError(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantCode    string
		wantLimits  []string
		wantDetails bool
	}{
		{"canceled", context.Canceled, "cancelled", []string{}, false},
		{"deadline", context.DeadlineExceeded, "cancelled", []string{}, false},
		{"contract", &evidence.ContractError{Field: "config.model", Reason: "bad value"}, "cli_blocked", []string{"invalid_input"}, true},
		{"preflight", &evidence.PreflightError{Code: "identity_hash_mismatch"}, "cli_blocked", []string{"identity_hash_mismatch"}, false},
		{"prep_blocked", &iyconfig.PreparationError{Code: 2, Reason: "polystrata_config_model_missing"}, "cli_blocked", []string{"polystrata_config_model_missing"}, false},
		{"prep_error", &iyconfig.PreparationError{Code: 4, Reason: "io_error"}, "cli_error", []string{"io_error"}, false},
		{"unsupported", &evidence.UnsupportedFormatError{Artifact: "config", SavedVersion: 2}, "cli_blocked", []string{"unsupported_format"}, false},
		{"evidence", &evidence.EvidenceError{Code: "schema_mismatch"}, "cli_error", []string{"schema_mismatch"}, false},
		{"generic", errors.New("unexpected disk failure"), "cli_error", []string{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyCandidateDescribeError(tc.err)
			if got == nil || got.Code != tc.wantCode || !slices.Equal(got.Limitations, tc.wantLimits) {
				t.Fatalf("got %+v, want code=%s limits=%v", got, tc.wantCode, tc.wantLimits)
			}
			if tc.wantDetails && len(got.Details) == 0 {
				t.Fatalf("expected non-empty details for %s: %+v", tc.name, got)
			}
		})
	}
}
