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
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")

	validTOMLBytes, err := os.ReadFile(filepath.Join(root, "cli", "tests", "fixtures", "config", "valid.toml"))
	if err != nil {
		t.Fatalf("read valid.toml: %v", err)
	}

	t.Run("loopback_case_and_ipv4_mapped_parity", func(t *testing.T) {
		tmp := t.TempDir()
		fixtureBundle := filepath.Join(root, "cli", "tests", "fixtures", "contracts", "bundle.valid.json")
		baseTOML := strings.Replace(
			string(validTOMLBytes),
			`path = "../contracts/bundle.valid.json"`,
			`path = "`+filepath.ToSlash(fixtureBundle)+`"`,
			1,
		)

		cases := []struct {
			name     string
			endpoint string
			wantCode int
		}{
			{"ipv4_control", "http://127.0.0.1:8080", 0},
			{"uppercase_localhost", "http://LOCALHOST:8080", 0},
			{"mixed_scheme_and_localhost", "HTTP://LocalHost:8080/", 0},
			{"ipv4_mapped_loopback", "http://[::ffff:127.0.0.1]:8080", 0},
			{"ipv4_mapped_non_loopback", "http://[::ffff:10.0.0.1]:8080", 2},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfgPath := filepath.Join(tmp, tc.name+".toml")
				content := strings.Replace(baseTOML, `url = "http://127.0.0.1:8080"`, `url = "`+tc.endpoint+`"`, 1)
				if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				args := []string{"config", "describe", "--candidate", cfgPath}
				goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
				pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
				if goCode != tc.wantCode || pyCode != tc.wantCode {
					t.Fatalf("%s codes: go=%d (%q) py=%d (%q) want=%d", tc.name, goCode, goErr, pyCode, pyErr, tc.wantCode)
				}
				if g, p := canonicalizeJSON(t, "go "+tc.name, goOut), canonicalizeJSON(t, "py "+tc.name, pyOut); g != p {
					t.Errorf("%s mismatch:\nGO: %s\nPY: %s", tc.name, g, p)
				}
			})
		}
	})

	t.Run("symlink_dir_dotdot_traversal_parity", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory symlink traversal test")
		}
		work := t.TempDir()
		group := filepath.Join(work, "group")
		subdir := filepath.Join(group, "subdir")
		if err := os.MkdirAll(subdir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("group", "subdir"), filepath.Join(work, "current")); err != nil {
			t.Fatal(err)
		}
		fixtureBundleBytes, err := os.ReadFile(filepath.Join(root, "cli", "tests", "fixtures", "contracts", "bundle.valid.json"))
		if err != nil {
			t.Fatal(err)
		}
		remoteBundle := filepath.Join(group, "remote.json")
		if err := os.WriteFile(remoteBundle, fixtureBundleBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		// 1. config describe --candidate current/../candidate.toml (run from work dir)
		candPath := filepath.Join(group, "candidate.toml")
		candContent := strings.Replace(
			string(validTOMLBytes),
			`path = "../contracts/bundle.valid.json"`,
			`path = "remote.json"`,
			1,
		)
		if err := os.WriteFile(candPath, []byte(candContent), 0o600); err != nil {
			t.Fatal(err)
		}
		runPyInDir := func(dir string, args ...string) (int, []byte, []byte) {
			exe, pyArgs := pythonExec(root, append([]string{"-B", "-m", "inferyard"}, args...)...)
			return runCLI(t, dir, env, exe, pyArgs...)
		}

		args1 := []string{"config", "describe", "--candidate", "current/../candidate.toml"}
		goCode, goOut, goErr := runCLI(t, work, env, goBin, args1...)
		pyCode, pyOut, pyErr := runPyInDir(work, args1...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("candidate symlink/.. codes: go=%d (%q) py=%d (%q)", goCode, goErr, pyCode, pyErr)
		}
		if g, p := canonicalizeJSON(t, "go cand", goOut), canonicalizeJSON(t, "py cand", pyOut); g != p {
			t.Errorf("candidate symlink/.. mismatch:\nGO: %s\nPY: %s", g, p)
		}

		// 2. candidate TOML containing bundle.path = "current/../remote.json"
		//    Create a symlink inside work (current -> group/subdir), candidate in work/rel.toml.
		relCand := filepath.Join(work, "rel.toml")
		relContent := strings.Replace(
			string(validTOMLBytes),
			`path = "../contracts/bundle.valid.json"`,
			`path = "current/../remote.json"`,
			1,
		)
		if err := os.WriteFile(relCand, []byte(relContent), 0o600); err != nil {
			t.Fatal(err)
		}
		args2 := []string{"config", "describe", "--candidate", relCand}
		goCode, goOut, goErr = runCLI(t, work, env, goBin, args2...)
		pyCode, pyOut, pyErr = runPyInDir(work, args2...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("bundle.path symlink/.. codes: go=%d (%q) py=%d (%q)", goCode, goErr, pyCode, pyErr)
		}
		if g, p := canonicalizeJSON(t, "go rel", goOut), canonicalizeJSON(t, "py rel", pyOut); g != p {
			t.Errorf("bundle.path symlink/.. mismatch:\nGO: %s\nPY: %s", g, p)
		}

		// 3. progress --workspace current/../ws (initialized via Python inferyard init)
		wsPath := filepath.Join(group, "ws")
		initCode, _, initErr := runPyInDir(root, "init", "--out", wsPath)
		if initCode != 0 {
			t.Fatalf("python inferyard init failed (%d): %s", initCode, initErr)
		}
		args3 := []string{"progress", "--workspace", "current/../ws"}
		goCode, goOut, goErr = runCLI(t, work, env, goBin, args3...)
		pyCode, pyOut, pyErr = runPyInDir(work, args3...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("progress symlink/.. codes: go=%d (%q) py=%d (%q)", goCode, goErr, pyCode, pyErr)
		}
		if g, p := canonicalizeJSON(t, "go progress", goOut), canonicalizeJSON(t, "py progress", pyOut); g != p {
			t.Errorf("progress symlink/.. mismatch:\nGO: %s\nPY: %s", g, p)
		}
	})
}
