//go:build !windows

package community

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const communityLockHelperEnv = "INFERYARD_COMMUNITY_LOCK_HELPER"

func TestCommunityAuthLockSubprocessHelper(t *testing.T) {
	mode := os.Getenv(communityLockHelperEnv)
	if mode == "" {
		return
	}
	authPath := os.Getenv("INFERYARD_AUTH_PATH")
	supaURL := os.Getenv("INFERYARD_SUPABASE_URL")
	switch mode {
	case "hold_and_write":
		err := withCredentialsLock(authPath, func() error {
			fmt.Println("LOCKED")
			time.Sleep(350 * time.Millisecond)
			return writeCredsAtomic(authPath, Credentials{
				SchemaVersion: 1,
				SupabaseURL:   supaURL,
				AccessToken:   "tok-cross-proc",
				RefreshToken:  "ref-cross-proc",
				UserID:        "11111111-1111-1111-1111-111111111111",
				GitHubLogin:   "lock_tester",
				UpdatedAt:     "2026-12-10T10:00:00+00:00",
			})
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	case "check_logged_out":
		st := CLIAuthStatus()
		if st.Authenticated {
			fmt.Fprintf(os.Stderr, "expected unauthenticated, got %+v\n", st)
			os.Exit(3)
		}
		fmt.Println("UNAUTHENTICATED")
		os.Exit(0)
	}
}

func TestCrossProcessAuthLockUnix(t *testing.T) {
	tmp := t.TempDir()
	authPath := filepath.Join(tmp, "auth.json")
	supaURL := "https://lock-interop.supabase.co"
	t.Setenv("INFERYARD_AUTH_PATH", authPath)
	t.Setenv("INFERYARD_SUPABASE_URL", supaURL)

	cmd := exec.Command(os.Args[0], "-test.run=^TestCommunityAuthLockSubprocessHelper$")
	cmd.Env = append(os.Environ(),
		communityLockHelperEnv+"=hold_and_write",
		"INFERYARD_AUTH_PATH="+authPath,
		"INFERYARD_SUPABASE_URL="+supaURL,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "LOCKED" {
		_ = cmd.Process.Kill()
		t.Fatalf("failed waiting for child lock acquisition: line=%q err=%v", line, err)
	}

	// Parent calls CLIAuthStatus while child holds the lock; parent must block until child finishes writing.
	start := time.Now()
	status := CLIAuthStatus()
	elapsed := time.Since(start)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child lock holder failed: %v", err)
	}
	if elapsed < 200*time.Millisecond {
		t.Fatalf("parent did not wait for child flock (elapsed=%v)", elapsed)
	}
	if !status.Authenticated || status.GitHubLogin != "lock_tester" {
		t.Fatalf("expected parent to observe credentials written under lock, got %+v", status)
	}

	// Parent logs out under lock; child process immediately sees unauthenticated.
	out, err := LogoutWithResult()
	if err != nil || !out.Removed {
		t.Fatalf("LogoutWithResult failed: out=%+v err=%v", out, err)
	}
	chk := exec.Command(os.Args[0], "-test.run=^TestCommunityAuthLockSubprocessHelper$")
	chk.Env = append(os.Environ(),
		communityLockHelperEnv+"=check_logged_out",
		"INFERYARD_AUTH_PATH="+authPath,
		"INFERYARD_SUPABASE_URL="+supaURL,
	)
	chkOut, err := chk.CombinedOutput()
	if err != nil || !strings.Contains(string(chkOut), "UNAUTHENTICATED") {
		t.Fatalf("child check_logged_out failed: err=%v out=%s", err, chkOut)
	}
}
