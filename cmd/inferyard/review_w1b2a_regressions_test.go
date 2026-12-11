package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestW1b2aReviewRegressionsSymlinkDotDotAndLoopback(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "INFERYARD_NO_DAEMON=1")

	validTOML := readValidTOMLFixture(t, root)

	t.Run("loopback_case_and_ipv4_mapped", func(t *testing.T) {
		tmp := canonicalTempDir(t)
		fixtureBundle := writeConfigParityBundle(t, root, tmp)
		baseTOML := strings.Replace(
			validTOML,
			`path = "../contracts/bundle.valid.json"`,
			`path = "`+filepath.ToSlash(fixtureBundle)+`"`,
			1,
		)

		cases := []struct {
			name       string
			endpoint   string
			wantCode   int
			wantStatus string
		}{
			{"ipv4_control", "http://127.0.0.1:8080", 0, "prepared"},
			{"uppercase_localhost", "http://LOCALHOST:8080", 0, "prepared"},
			{"mixed_scheme_and_localhost", "HTTP://LocalHost:8080/", 0, "prepared"},
			{"ipv4_mapped_loopback", "http://[::ffff:127.0.0.1]:8080", 0, "prepared"},
			{"ipv4_mapped_non_loopback", "http://[::ffff:10.0.0.1]:8080", 2, "blocked"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfgPath := filepath.Join(tmp, tc.name+".toml")
				content := strings.Replace(baseTOML, `url = "http://127.0.0.1:8080"`, `url = "`+tc.endpoint+`"`, 1)
				if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				code, out, stderr := runCLI(t, root, env, goBin, "config", "describe", "--candidate", cfgPath)
				if code != tc.wantCode {
					t.Fatalf("%s exit=%d want %d (stderr=%q out=%s)", tc.name, code, tc.wantCode, stderr, out)
				}
				doc := decodeJSONMap(t, tc.name, out)
				if doc["status"] != tc.wantStatus {
					t.Errorf("%s status=%v want %q (out=%s)", tc.name, doc["status"], tc.wantStatus, out)
				}
			})
		}
	})

	t.Run("symlink_dir_dotdot_traversal", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory symlink traversal test")
		}
		work := canonicalTempDir(t)
		group := filepath.Join(work, "group")
		subdir := filepath.Join(group, "subdir")
		if err := os.MkdirAll(subdir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("group", "subdir"), filepath.Join(work, "current")); err != nil {
			t.Fatal(err)
		}
		remoteBundle := filepath.Join(group, "remote.json")
		if err := os.WriteFile(remoteBundle, []byte(fixtureValidBundleJSON), 0o600); err != nil {
			t.Fatal(err)
		}

		// 1. config describe --candidate current/../candidate.toml (resolved via group/subdir/.. = group/)
		candPath := filepath.Join(group, "candidate.toml")
		candContent := strings.Replace(
			validTOML,
			`path = "../contracts/bundle.valid.json"`,
			`path = "remote.json"`,
			1,
		)
		if err := os.WriteFile(candPath, []byte(candContent), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, stderr := runCLI(t, work, env, goBin, "config", "describe", "--candidate", "current/../candidate.toml")
		if code != 0 {
			t.Fatalf("candidate symlink/.. exit=%d (%q): %s", code, stderr, out)
		}
		dCode, dOut, dErr := runCLI(t, work, env, goBin, "config", "describe", "--candidate", candPath)
		if dCode != 0 {
			t.Fatalf("direct candidate exit=%d (%q): %s", dCode, dErr, dOut)
		}
		if canonicalizeJSON(t, "symlink cand", out) != canonicalizeJSON(t, "direct cand", dOut) {
			t.Errorf("symlink cand mismatch:\nSYM:    %s\nDIRECT: %s", out, dOut)
		}

		// 2. candidate TOML containing bundle.path = "current/../remote.json"
		relCand := filepath.Join(work, "rel.toml")
		relContent := strings.Replace(
			validTOML,
			`path = "../contracts/bundle.valid.json"`,
			`path = "current/../remote.json"`,
			1,
		)
		if err := os.WriteFile(relCand, []byte(relContent), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, stderr = runCLI(t, work, env, goBin, "config", "describe", "--candidate", relCand)
		if code != 0 {
			t.Fatalf("bundle.path symlink/.. exit=%d (%q): %s", code, stderr, out)
		}
		relDoc := decodeJSONMap(t, "symlink bundle", out)
		if relDoc["status"] != "prepared" {
			t.Errorf("expected status=prepared, got %s", out)
		}

		// 3. progress --workspace current/../ws matches direct progress --workspace <group/ws>.
		wsPath := filepath.Join(group, "ws")
		initCode, _, initErr := runCLI(t, root, env, goBin, "init", "--out", wsPath)
		if initCode != 0 {
			t.Fatalf("inferyard init failed (%d): %s", initCode, initErr)
		}
		directCode, directOut, directErr := runCLI(t, work, env, goBin, "progress", "--workspace", wsPath)
		symCode, symOut, symErr := runCLI(t, work, env, goBin, "progress", "--workspace", "current/../ws")
		if directCode != 0 || symCode != 0 {
			t.Fatalf("progress codes: direct=%d (%q) sym=%d (%q)", directCode, directErr, symCode, symErr)
		}
		if canonicalizeJSON(t, "direct progress", directOut) != canonicalizeJSON(t, "sym progress", symOut) {
			t.Errorf("progress symlink/.. mismatch:\nSYM:    %s\nDIRECT: %s", symOut, directOut)
		}
	})
}
