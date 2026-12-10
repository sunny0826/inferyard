package evidence

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolvePathSymlinkDotDotAndLoops(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory symlink traversal test")
	}
	base, err := ResolvePath(t.TempDir())
	if err != nil {
		t.Fatalf("ResolvePath(TempDir): %v", err)
	}
	group := filepath.Join(base, "group")
	subdir := filepath.Join(group, "subdir")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(group, "candidate.toml")
	if err := os.WriteFile(targetFile, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "current")
	if err := os.Symlink(filepath.Join("group", "subdir"), link); err != nil {
		t.Fatal(err)
	}

	raw := JoinRaw(base, filepath.Join("current", "..", "candidate.toml"))
	// JoinRaw must NOT collapse "current/.."; note filepath.Join("current","..","x") would!
	rawPreserved := JoinRaw(base, "current/../candidate.toml")
	if !strings.Contains(rawPreserved, "current/../candidate.toml") {
		t.Fatalf("JoinRaw collapsed '..': %q (control: %q)", rawPreserved, raw)
	}
	got, err := ResolvePath(rawPreserved)
	if err != nil || got != targetFile {
		t.Fatalf("ResolvePath(%q) = (%q, %v), want %q", rawPreserved, got, err, targetFile)
	}
	gotStrict, err := ResolvePathStrict(rawPreserved)
	if err != nil || gotStrict != targetFile {
		t.Fatalf("ResolvePathStrict(%q) = (%q, %v), want %q", rawPreserved, gotStrict, err, targetFile)
	}

	nonExist := JoinRaw(base, "current/../future/file.json")
	wantNonExist := filepath.Join(group, "future", "file.json")
	gotNonExist, err := ResolvePath(nonExist)
	if err != nil || gotNonExist != wantNonExist {
		t.Fatalf("ResolvePath(%q) = (%q, %v), want %q", nonExist, gotNonExist, err, wantNonExist)
	}
	if _, err := ResolvePathStrict(nonExist); err == nil {
		t.Fatalf("ResolvePathStrict(%q) expected error for missing target", nonExist)
	}

	loopA := filepath.Join(base, "loopA")
	loopB := filepath.Join(base, "loopB")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePath(loopA); err == nil {
		t.Fatal("expected symlink loop error")
	}
}

func TestAbsolutePreserveLinksKeepsDotDot(t *testing.T) {
	got, err := AbsolutePreserveLinks("current/../candidate.toml")
	if err != nil {
		t.Fatalf("AbsolutePreserveLinks: %v", err)
	}
	if !strings.HasSuffix(got, string(os.PathSeparator)+"current/../candidate.toml") {
		t.Fatalf("AbsolutePreserveLinks collapsed '..': %q", got)
	}
}
