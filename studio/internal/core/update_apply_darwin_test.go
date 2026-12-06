//go:build darwin

package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func setupFakeDarwinApp(t *testing.T, root, name, versionText string) (appDir, exePath string) {
	t.Helper()
	appDir = filepath.Join(root, name)
	exePath = filepath.Join(appDir, "Contents", "MacOS", "inferyard-studio")
	mustWriteFile(t, exePath, []byte(versionText), 0o755)
	return appDir, exePath
}

func TestApplyDarwinUpdateSwapAndRollbackBeforeShutdown(t *testing.T) {
	tmp := t.TempDir()
	installParent, stagingDir := filepath.Join(tmp, "apps"), filepath.Join(tmp, "staging")
	mustMkdir(t, installParent, stagingDir)
	appDir, exePath := setupFakeDarwinApp(t, installParent, "InferYard Studio.app", "old-version")

	var cmds []string
	var shutdownCalls, quitCalls int
	runner := func(_ context.Context, name string, args ...string) ([]byte, error) {
		cmds = append(cmds, name+" "+args[0])
		switch name {
		case "hdiutil":
			if args[0] == "attach" {
				_, _ = setupFakeDarwinApp(t, args[4], "InferYard Studio.app", "new-version")
			}
		case "ditto":
			_, _ = setupFakeDarwinApp(t, filepath.Dir(args[1]), filepath.Base(args[1]), "new-version")
		}
		return nil, nil
	}

	plan := platformApplyPlan{
		ArtifactPath: filepath.Join(stagingDir, "update.dmg"), StagingDir: stagingDir,
		ExePath: exePath, AppPath: appDir, InstallDir: installParent, SkipRelaunch: true,
		Shutdown:    func() error { shutdownCalls++; return nil },
		RequestQuit: func() { quitCalls++ }, RunCmd: runner,
	}
	err := applyDarwinUpdate(context.Background(), plan, func(string, string) error { return syscall.ENOTSUP })
	var ce *updateCheckError
	if !errors.As(err, &ce) || ce.code != "update_apply_failed" || shutdownCalls != 0 || quitCalls != 0 {
		t.Fatalf("unexpected ENOTSUP result: err=%v shutdown=%d quit=%d", err, shutdownCalls, quitCalls)
	}
	assertOnlyApp := func(wantContent string) {
		t.Helper()
		if got, rerr := os.ReadFile(exePath); rerr != nil || string(got) != wantContent {
			t.Fatalf("exe content=%q err=%v, want %q", string(got), rerr, wantContent)
		}
		if entries, derr := os.ReadDir(installParent); derr != nil || len(entries) != 1 || entries[0].Name() != "InferYard Studio.app" {
			t.Fatalf("unexpected installParent entries=%v err=%v", entries, derr)
		}
	}
	assertOnlyApp("old-version")

	cmds = nil
	mustMkdir(t, stagingDir)
	must(t, applyPlatformUpdate(context.Background(), plan))
	if shutdownCalls != 1 || quitCalls != 1 {
		t.Fatalf("expected 1 shutdown and 1 quit call, got shutdown=%d quit=%d", shutdownCalls, quitCalls)
	}
	assertOnlyApp("new-version")
	mustNotExist(t, stagingDir)
	if !slices.Contains(cmds, "hdiutil attach") || !slices.Contains(cmds, "hdiutil detach") || !slices.Contains(cmds, "ditto "+filepath.Join(stagingDir, "mount", "InferYard Studio.app")) {
		t.Fatalf("unexpected macOS apply commands: %v", cmds)
	}
}
