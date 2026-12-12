package evidence

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func shortPathName(t *testing.T, p string) string {
	t.Helper()
	long, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, syscall.MAX_PATH)
	n, err := syscall.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) > len(buf) {
		t.Fatalf("GetShortPathName(%q): n=%d err=%v", p, n, err)
	}
	return syscall.UTF16ToString(buf[:n])
}

func TestResolvePathExpandsShortNamesLikeEvalSymlinks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Long Directory Name For Short Alias")
	if err := os.MkdirAll(filepath.Join(dir, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	short := shortPathName(t, filepath.Join(dir, "child"))
	want, err := filepath.EvalSymlinks(short)
	if err != nil {
		t.Fatal(err)
	}
	for _, strict := range []bool{false, true} {
		resolve := ResolvePath
		if strict {
			resolve = ResolvePathStrict
		}
		got, err := resolve(short)
		if err != nil {
			t.Fatalf("resolve(%q, strict=%v): %v", short, strict, err)
		}
		if got != want {
			t.Fatalf("resolve(%q, strict=%v) = %q, want %q", short, strict, got, want)
		}
	}
	missing, err := ResolvePath(filepath.Join(short, "not-yet"))
	if err != nil {
		t.Fatal(err)
	}
	if missing != filepath.Join(want, "not-yet") {
		t.Fatalf("ResolvePath(missing tail) = %q, want %q", missing, filepath.Join(want, "not-yet"))
	}
}
