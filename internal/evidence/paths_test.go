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

	rawPreserved := JoinRaw(base, "current/../candidate.toml")
	if !strings.Contains(rawPreserved, "current/../candidate.toml") {
		t.Fatalf("JoinRaw collapsed '..': %q", rawPreserved)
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

func TestJoinRawWindowsDriveRootedAndRelative(t *testing.T) {
	cases := []struct {
		name string
		base string
		rel  string
		want string
	}{
		{"drive_rooted_backslash", `C:\work`, `\configs\candidate.toml`, `C:\configs\candidate.toml`},
		{"drive_rooted_keeps_dotdot", `C:\work\sub`, `\current\..\candidate.toml`, `C:\current\..\candidate.toml`},
		{"drive_rooted_slash", `C:\work`, `/configs/candidate.toml`, `C:/configs/candidate.toml`},
		{"unc_rooted", `\\srv\share\work`, `\bundles\standard.json`, `\\srv\share\bundles\standard.json`},
		{"extended_unc_rooted", `\\?\UNC\server\share\work`, `\bundles\standard.json`, `\\?\UNC\server\share\bundles\standard.json`},
		{"extended_unc_lowercase_rooted", `\\?\unc\server\share\work`, `\bundles\..\standard.json`, `\\?\unc\server\share\bundles\..\standard.json`},
		{"extended_drive_rooted", `\\?\C:\work`, `\bundles\standard.json`, `\\?\C:\bundles\standard.json`},
		{"same_drive_relative", `C:\work`, `c:sub\..\candidate.toml`, `C:\work\sub\..\candidate.toml`},
		{"other_drive_relative", `C:\work`, `D:sub\candidate.toml`, `D:sub\candidate.toml`},
		{"full_drive_abs", `C:\work`, `D:\configs\..\candidate.toml`, `D:\configs\..\candidate.toml`},
		{"full_unc_abs", `C:\work`, `\\srv\share\a\..\b.toml`, `\\srv\share\a\..\b.toml`},
		{"ordinary_relative", `C:\work`, `current\..\candidate.toml`, `C:\work\current\..\candidate.toml`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := joinRawForOS("windows", tc.base, tc.rel); got != tc.want {
				t.Errorf("joinRawForOS(windows, %q, %q) = %q, want %q", tc.base, tc.rel, got, tc.want)
			}
		})
	}
}

func TestWindowsRootedPathNative(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows native drive-rooted path test")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	vol := filepath.VolumeName(cwd)
	got, err := AbsolutePreserveLinks(`\configs\..\candidate.toml`)
	if err != nil {
		t.Fatalf("AbsolutePreserveLinks: %v", err)
	}
	want := vol + `\configs\..\candidate.toml`
	if got != want {
		t.Fatalf("AbsolutePreserveLinks = %q, want %q", got, want)
	}
}
