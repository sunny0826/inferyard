//go:build !windows

package engines

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".installation-") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}

func TestPublishTempExclusiveFallback(t *testing.T) {
	enotsupLink := func(string, string) error { return syscall.ENOTSUP }
	payload := []byte("{\n  \"family\": \"llama-cpp\"\n}\n")

	t.Run("new_target_via_rename_no_replace", func(t *testing.T) {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			t.Skip("renameNoReplace supported natively on darwin and linux")
		}
		dir := t.TempDir()
		target := filepath.Join(dir, "inst.json")
		if err := atomicWriteExclusiveWith(dir, target, payload, enotsupLink, renameNoReplace); err != nil {
			t.Fatalf("atomicWriteExclusiveWith failed: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("content mismatch: got %q, want %q", got, payload)
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("stat target: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("existing_target_preserves_content", func(t *testing.T) {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			t.Skip("renameNoReplace supported natively on darwin and linux")
		}
		dir := t.TempDir()
		existing := writeTestFile(t, filepath.Join(dir, "existing.json"), []byte("keep-original"), 0o600)
		err := atomicWriteExclusiveWith(dir, existing, payload, enotsupLink, renameNoReplace)
		if !errors.Is(err, errOutputExists) {
			t.Fatalf("expected errOutputExists, got %v", err)
		}
		got, readErr := os.ReadFile(existing)
		if readErr != nil {
			t.Fatalf("read existing: %v", readErr)
		}
		if string(got) != "keep-original" {
			t.Fatalf("existing file clobbered: got %q", got)
		}
		assertNoTempFiles(t, dir)

		// Dangling symlink at destination must also fail with errOutputExists without overwriting.
		dangling := filepath.Join(dir, "dangling.json")
		if err := os.Symlink(filepath.Join(dir, "missing.json"), dangling); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err = atomicWriteExclusiveWith(dir, dangling, payload, enotsupLink, renameNoReplace)
		if !errors.Is(err, errOutputExists) {
			t.Fatalf("expected errOutputExists for dangling symlink, got %v", err)
		}
		if !isSymlink(dangling) {
			t.Fatalf("dangling symlink was altered")
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("both_enotsup_leaves_no_target", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "never-created.json")
		err := atomicWriteExclusiveWith(dir, target, payload, enotsupLink, enotsupLink)
		if !errors.Is(err, syscall.ENOTSUP) {
			t.Fatalf("expected ENOTSUP, got %v", err)
		}
		if lexists(target) {
			t.Fatalf("finalTarget %q must not exist after failed publish", target)
		}
		assertNoTempFiles(t, dir)
	})
}
