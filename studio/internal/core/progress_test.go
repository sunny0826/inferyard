package core

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/evidence"
	iyprogress "inferyard/internal/progress"
	"inferyard/studio/internal/inferyard"
)

func newNoCLIProgressService(t *testing.T, ws *string) *Service {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := New(ctx, Options{
		SettingsPath:  filepath.Join(t.TempDir(), "settings.json"),
		HostStatePath: filepath.Join(t.TempDir(), "host.json"),
		Execute: func(_ context.Context, bin string, args ...string) (inferyard.Execution, error) {
			panic("unexpected CLI execution in pure-Go Progress: " + bin)
		},
	})
	must(t, err)
	s.settings.InferyardPath = nil
	s.settings.WorkspaceRoot = ws
	return s
}

func initTestProgressWorkspace(t *testing.T, bundleNames ...string) string {
	t.Helper()
	ws := t.TempDir()
	entries := make([]map[string]any, 0, len(bundleNames))
	for _, name := range bundleNames {
		raw, err := bundles.BundleBytes(name)
		must(t, err)
		mustWriteFile(t, filepath.Join(ws, "bundles", name+".json"), raw, 0o600)
		entries = append(entries, map[string]any{
			"bundle":        name,
			"bundle_source": "builtin",
			"bundle_sha256": evidence.SHA256Bytes(raw),
		})
	}
	mustWriteJSON(t, filepath.Join(ws, "preparation.json"), map[string]any{
		"kind":            "community_init.v1",
		"schema_version":  evidence.SchemaVersion,
		"bundles":         entries,
		"default_bundles": bundleNames,
	}, 0o600)
	return ws
}

func assertProgressBlocked(t *testing.T, resp ProgressResponse, apiErr *ApiError) {
	t.Helper()
	if resp.ExitCode != inferyard.ExitBlocked || resp.Status != inferyard.MapExitCode(inferyard.ExitBlocked) || resp.Progress != nil {
		t.Fatalf("expected ExitBlocked response with nil progress, got %+v", resp)
	}
	if apiErr == nil || apiErr.Code != "workspace_artifact_unreadable" || !slices.Equal(apiErr.Limitations, []string{"workspace_artifact_unreadable"}) {
		t.Fatalf("expected workspace_artifact_unreadable ApiError, got %+v", apiErr)
	}
}

func assertProgressOK(t *testing.T, resp ProgressResponse, apiErr *ApiError, wantPreflight, wantAction string) *inferyard.WorkspaceProgress {
	t.Helper()
	mustAPI(t, apiErr)
	if resp.ExitCode != inferyard.ExitComplete || resp.Status != inferyard.MapExitCode(inferyard.ExitComplete) || resp.Progress == nil {
		t.Fatalf("unexpected Progress response: %+v", resp)
	}
	if resp.Progress.DevicePreflight.Status != wantPreflight || resp.Progress.NextAction != wantAction {
		t.Fatalf("unexpected progress state: got preflight=%q action=%q, want preflight=%q action=%q",
			resp.Progress.DevicePreflight.Status, resp.Progress.NextAction, wantPreflight, wantAction)
	}
	return resp.Progress
}

func TestProgressAndProgressCachedSucceedWithoutCLI(t *testing.T) {
	ws := initTestProgressWorkspace(t, "zh-core", "zh-svg-pelican")
	s := newNoCLIProgressService(t, &ws)

	resp, apiErr := s.Progress(context.Background())
	prog := assertProgressOK(t, resp, apiErr, "missing", "device_check")
	if prog.Kind != "progress" || prog.ProgressVersion != 2 || len(prog.Bundles) != 2 {
		t.Fatalf("unexpected parsed workspace progress: %+v", prog)
	}

	cached, cachedErr := s.ProgressCached(context.Background())
	assertProgressOK(t, cached, cachedErr, "missing", "device_check")
}

func TestProgressCachedHitsAndInvalidatesOnWorkspaceChange(t *testing.T) {
	ws := initTestProgressWorkspace(t, "zh-core")
	s := newNoCLIProgressService(t, &ws)

	origInspect := inspectWorkspace
	var calls int
	inspectWorkspace = func(ctx context.Context, opts iyprogress.InspectOptions) (map[string]any, error) {
		calls++
		return origInspect(ctx, opts)
	}
	t.Cleanup(func() { inspectWorkspace = origInspect })

	first, apiErr := s.ProgressCached(context.Background())
	prog1 := assertProgressOK(t, first, apiErr, "missing", "device_check")
	if calls != 1 {
		t.Fatalf("expected 1 inspection on cold cache, got %d", calls)
	}
	prog1.NextAction = "mutated_by_caller"

	second, apiErr := s.ProgressCached(context.Background())
	assertProgressOK(t, second, apiErr, "missing", "device_check")
	if calls != 1 {
		t.Fatalf("expected cache hit without re-inspecting, got calls=%d", calls)
	}

	mustWriteJSON(t, filepath.Join(ws, "preflight", "device-1", "device-preflight.json"), map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	}, 0o600)

	third, apiErr := s.ProgressCached(context.Background())
	assertProgressOK(t, third, apiErr, "ok", "prepare_candidate")
	if calls != 2 {
		t.Fatalf("expected cache invalidation after adding device-preflight.json, got calls=%d", calls)
	}

	fourth, apiErr := s.ProgressCached(context.Background())
	assertProgressOK(t, fourth, apiErr, "ok", "prepare_candidate")
	if calls != 2 {
		t.Fatalf("expected second cache hit after preflight update, got calls=%d", calls)
	}
}

func TestProgressBlockedOnUninitializedOrCorruptedWorkspace(t *testing.T) {
	t.Run("uninitialized", func(t *testing.T) {
		ws := t.TempDir()
		s := newNoCLIProgressService(t, &ws)
		resp, apiErr := s.Progress(context.Background())
		assertProgressBlocked(t, resp, apiErr)
		cachedResp, cachedErr := s.ProgressCached(context.Background())
		assertProgressBlocked(t, cachedResp, cachedErr)
	})

	t.Run("corrupted_preparation", func(t *testing.T) {
		ws := t.TempDir()
		mustWriteFile(t, filepath.Join(ws, "preparation.json"), []byte("{not-json"), 0o600)
		s := newNoCLIProgressService(t, &ws)
		resp, apiErr := s.Progress(context.Background())
		assertProgressBlocked(t, resp, apiErr)
	})

	t.Run("corrupted_preflight", func(t *testing.T) {
		ws := initTestProgressWorkspace(t, "zh-core")
		mustWriteFile(t, filepath.Join(ws, "preflight", "device-preflight.json"), []byte(`{"kind":"wrong"}`), 0o600)
		s := newNoCLIProgressService(t, &ws)
		resp, apiErr := s.Progress(context.Background())
		assertProgressBlocked(t, resp, apiErr)
	})
}

func TestProgressCancelledContext(t *testing.T) {
	ws := initTestProgressWorkspace(t, "zh-core")
	s := newNoCLIProgressService(t, &ws)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, apiErr := s.Progress(cancelledCtx); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on Progress, got %+v", apiErr)
	}
	if _, apiErr := s.ProgressCached(cancelledCtx); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on cold ProgressCached, got %+v", apiErr)
	}

	if _, apiErr := s.ProgressCached(context.Background()); apiErr != nil {
		t.Fatalf("warm cache setup failed: %+v", apiErr)
	}
	if _, apiErr := s.ProgressCached(cancelledCtx); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on warm ProgressCached, got %+v", apiErr)
	}

	origInspect := inspectWorkspace
	inspectWorkspace = func(context.Context, iyprogress.InspectOptions) (map[string]any, error) {
		return nil, context.DeadlineExceeded
	}
	t.Cleanup(func() { inspectWorkspace = origInspect })

	if _, apiErr := s.Progress(context.Background()); apiErr == nil || apiErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on DeadlineExceeded from InspectWorkspace, got %+v", apiErr)
	}
}

func TestProgressInspectOptionsPassesExternalDirsOnlyWhenDistinct(t *testing.T) {
	ws := initTestProgressWorkspace(t, "zh-core")
	s := newNoCLIProgressService(t, &ws)

	defaultOpts := s.progressInspectOptions(s.userSettings(), ws)
	if defaultOpts.Workspace != ws || defaultOpts.Results != "" || defaultOpts.Reports != "" {
		t.Fatalf("expected default empty Results/Reports overrides, got %+v", defaultOpts)
	}

	extResults := filepath.Join(t.TempDir(), "ext-results")
	extWS := filepath.Join(t.TempDir(), "ext-ws")
	s.paths = &BoundPaths{Workspace: extWS, Results: extResults}

	extOpts := s.progressInspectOptions(s.userSettings(), ws)
	if extOpts.Results != extResults || extOpts.Reports != filepath.Join(extWS, "reports") {
		t.Fatalf("expected explicit external Results/Reports overrides, got %+v", extOpts)
	}
}
