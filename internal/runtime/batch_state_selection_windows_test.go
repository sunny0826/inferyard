//go:build windows

package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"inferyard/internal/analysis"
)

func winShortPathName(t *testing.T, p string) string {
	t.Helper()
	longPtr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatalf("UTF16PtrFromString(%q): %v", p, err)
	}
	n, err := windows.GetShortPathName(longPtr, nil, 0)
	if err != nil || n == 0 {
		t.Fatalf("GetShortPathName size(%q): n=%d err=%v", p, n, err)
	}
	buf := make([]uint16, n)
	written, err := windows.GetShortPathName(longPtr, &buf[0], n)
	if err != nil || written == 0 {
		t.Fatalf("GetShortPathName(%q): written=%d err=%v", p, written, err)
	}
	return windows.UTF16ToString(buf[:written])
}

func TestResolveResumeSourceWindowsNativeShortPath(t *testing.T) {
	base := t.TempDir()
	longRoot := filepath.Join(base, "runneradmin_long_profile_directory", "batch-win83")
	runDir := filepath.Join(longRoot, "runs", "run-01")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonRoot, err := filepath.EvalSymlinks(longRoot)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", longRoot, err)
	}
	canonRun, err := filepath.EvalSymlinks(runDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", runDir, err)
	}
	shortFromRun := winShortPathName(t, canonRun)

	wantRun := &analysis.BatchRun{
		Path: filepath.Clean(canonRun),
		Trial: &analysis.TrialData{
			Run: map[string]any{"run_id": "run-01", "trial_id": "t1"},
		},
	}
	hist := PlanHistory{Root: filepath.Clean(canonRoot), Runs: []*analysis.BatchRun{wantRun}}

	got, err := resolveResumeSource(hist, shortFromRun)
	if err != nil || got != wantRun {
		t.Fatalf("resolveResumeSource failed for Windows short path %q (canon=%q): got=%+v err=%v",
			shortFromRun, canonRun, got, err)
	}

	outsideLong := filepath.Join(base, "other_long_batch_directory", "runs", "run-01")
	if err := os.MkdirAll(outsideLong, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideShort := winShortPathName(t, outsideLong)
	if _, err := resolveResumeSource(hist, outsideShort); err == nil {
		t.Fatalf("expected resume_source_not_in_batch for outside short path %q", outsideShort)
	}
}
