//go:build !windows

package community

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParityCrossProcessAuthLockUnix(t *testing.T) {
	uvPath := requireUV(t)
	root := repoRootForTest(t)
	cliDir := filepath.Join(root, "cli")
	tmp := t.TempDir()
	authPath := filepath.Join(tmp, "auth.json")
	supaURL := "https://lock-parity.supabase.co"
	t.Setenv("INFERYARD_AUTH_PATH", authPath)
	t.Setenv("INFERYARD_SUPABASE_URL", supaURL)

	// Python holds auth.json.lock, signals LOCKED, sleeps 350ms, writes auth.json atomically, and unlocks.
	pyScript := `
import sys, time
from pathlib import Path
from inferyard.community.auth import _credentials_lock, _write_creds_atomic

p = Path(sys.argv[1])
supa = sys.argv[2]
with _credentials_lock(p):
    print("LOCKED", flush=True)
    time.sleep(0.35)
    _write_creds_atomic(p, {
        "schema_version": 1,
        "supabase_url": supa,
        "access_token": "tok-cross-proc",
        "refresh_token": "ref-cross-proc",
        "user_id": "11111111-1111-1111-1111-111111111111",
        "github_login": "lock_tester",
        "avatar_url": "",
        "updated_at": "2026-12-10T10:00:00+00:00",
    })
`
	cmd := exec.Command(uvPath, "run", "--directory", cliDir, "--frozen", "python", "-c", pyScript, authPath, supaURL)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "INFERYARD_AUTH_PATH="+authPath, "INFERYARD_SUPABASE_URL="+supaURL)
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
		t.Fatalf("failed waiting for Python lock acquisition: line=%q err=%v", line, err)
	}

	// Go calls CLIAuthStatus while Python holds the lock; Go must block until Python finishes writing.
	start := time.Now()
	status := CLIAuthStatus()
	elapsed := time.Since(start)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("python lock holder failed: %v", err)
	}
	if elapsed < 200*time.Millisecond {
		t.Fatalf("Go did not wait for Python flock (elapsed=%v)", elapsed)
	}
	if !status.Authenticated || status.GitHubLogin != "lock_tester" {
		t.Fatalf("expected Go to observe credentials written by Python under lock, got %+v", status)
	}

	// Go logs out under lock; Python immediately sees unauthenticated.
	out, err := LogoutWithResult()
	if err != nil || !out.Removed {
		t.Fatalf("Go LogoutWithResult failed: out=%+v err=%v", out, err)
	}
	env := []string{"INFERYARD_AUTH_PATH=" + authPath, "INFERYARD_SUPABASE_URL=" + supaURL}
	pyOut, pyErr, err := runPythonCLI(t, env, "auth", "status")
	if err != nil {
		t.Fatalf("python auth status after Go logout failed: %v stderr=%s", err, pyErr)
	}
	if !strings.Contains(pyOut, `"authenticated": false`) {
		t.Fatalf("expected Python to see unauthenticated after Go logout, got: %s", pyOut)
	}
}
