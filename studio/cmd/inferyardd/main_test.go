package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/localnode"
)

func TestInferyarddVersionAndUsage(t *testing.T) {
	origVer, origCore := version, core.Version
	t.Cleanup(func() { version, core.Version = origVer, origCore })

	version = ""
	core.Version = "v0.0.46"
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--version exit=%d stderr=%s", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "inferyardd 0.0.46" {
		t.Fatalf("unexpected fallback version output: %q", got)
	}

	version = "1.2.3"
	stdout.Reset()
	if code := run([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--version with ldflags exit=%d stderr=%s", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "inferyardd 1.2.3" {
		t.Fatalf("unexpected overridden version output: %q", got)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"unknown-subcmd"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 for unknown subcommand, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unknown command") {
		t.Fatalf("expected unknown command error, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "node join") || !strings.Contains(stderr.String(), "node autostart") {
		t.Fatalf("expected usage to include node join and node autostart, got %q", stderr.String())
	}
}

func TestInferyarddRejectsTestOnlyFlagsAndMissingRequiredArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"node", "serve", "--sleep-helper"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 for unsupported --sleep-helper flag, got %d", code)
	}

	stderr.Reset()
	if code := run([]string{"service", "start", "--id", "svc-1"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 when --cmd missing, got %d", code)
	}
	if !strings.Contains(stderr.String(), "--id and --cmd are required") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{"job", "enqueue"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 when job --id missing, got %d", code)
	}
	if !strings.Contains(stderr.String(), "--id is required") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestBareSocketFlagConsistentUnderStateDirEnv(t *testing.T) {
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	stateDir, err := os.MkdirTemp(base, "iyd-cli-*")
	if err != nil {
		t.Fatalf("mkdir short temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })
	t.Setenv("INFERYARD_NODE_STATE_DIR", stateDir)
	t.Setenv("INFERYARD_NODE_SOCKET", "")

	wantSock := filepath.Join(stateDir, "custom.sock")
	gotSock, err := resolveClientSocket("", "custom.sock")
	if err != nil || gotSock != wantSock {
		t.Fatalf("resolveClientSocket(\"\", \"custom.sock\") = %q (err=%v), want %q", gotSock, err, wantSock)
	}

	binName := "inferyardd"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build inferyardd: %v\n%s", err, string(out))
	}

	serveCmd := exec.Command(binPath, "node", "serve", "--socket", "custom.sock", "--host-lock-dir", t.TempDir())
	stdoutPipe, err := serveCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var serveStderr bytes.Buffer
	serveCmd.Stderr = &serveStderr
	if err := serveCmd.Start(); err != nil {
		t.Fatalf("start inferyardd node serve: %v", err)
	}
	t.Cleanup(func() {
		if serveCmd.Process != nil {
			_ = serveCmd.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- serveCmd.Wait() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = serveCmd.Process.Kill()
				<-done
			}
		}
	})

	readyLineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		if sc.Scan() {
			readyLineCh <- sc.Text()
		}
	}()
	var ready readyNotice
	select {
	case line := <-readyLineCh:
		if err := json.Unmarshal([]byte(line), &ready); err != nil || !ready.Ready {
			t.Fatalf("invalid ready notice %q: err=%v stderr=%s", line, err, serveStderr.String())
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for inferyardd ready; stderr=%s", serveStderr.String())
	}
	if ready.Socket != wantSock {
		t.Fatalf("node serve bound %q, want %q", ready.Socket, wantSock)
	}

	// Run `inferyardd status --socket custom.sock` using ONLY INFERYARD_NODE_STATE_DIR (no --state-dir).
	statusCmd := exec.Command(binPath, "status", "--socket", "custom.sock")
	var statusOut, statusErr bytes.Buffer
	statusCmd.Stdout, statusCmd.Stderr = &statusOut, &statusErr
	if err := statusCmd.Run(); err != nil {
		t.Fatalf("inferyardd status --socket custom.sock failed: %v\nstderr=%s", err, statusErr.String())
	}
	var status localnode.StatusResult
	if err := json.Unmarshal(statusOut.Bytes(), &status); err != nil {
		t.Fatalf("decode status JSON: %v\nraw=%s", err, statusOut.String())
	}
	if status.PID != int64(ready.PID) || status.SocketPath != wantSock || status.DBIntegrity != "ok" {
		t.Fatalf("unexpected status for bare --socket: %+v (want pid=%d sock=%q)", status, ready.PID, wantSock)
	}
}

func TestNodeConnectHubFlags(t *testing.T) {
	validCases := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "single hub",
			args: []string{"--hub", "127.0.0.1:48860"},
			want: []string{"127.0.0.1:48860"},
		},
		{
			name: "repeated hubs",
			args: []string{"--hub", "127.0.0.1:48860", "--hub", "[::1]:48861"},
			want: []string{"127.0.0.1:48860", "[::1]:48861"},
		},
		{
			name: "comma-separated hubs with whitespace",
			args: []string{"--hub", " 127.0.0.1:48860 , hub.local:48862 "},
			want: []string{"127.0.0.1:48860", "hub.local:48862"},
		},
		{
			name: "repeated and comma-separated combined",
			args: []string{"--hub", "a.local:48860,b.local:48861", "--hub", "c.local:48862"},
			want: []string{"a.local:48860", "b.local:48861", "c.local:48862"},
		},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			cfg, ok := parseNodeConnectFlags(tc.args, &stderr)
			if !ok {
				t.Fatalf("parseNodeConnectFlags(%v) failed: %s", tc.args, stderr.String())
			}
			if !slices.Equal(cfg.hubs, tc.want) {
				t.Fatalf("cfg.hubs = %v, want %v", cfg.hubs, tc.want)
			}
		})
	}

	invalidCases := [][]string{
		{"--hub", ""},
		{"--hub", "   "},
		{"--hub", "127.0.0.1:48860,"},
		{"--hub", ",127.0.0.1:48860"},
		{"--hub", "127.0.0.1:48860,,10.0.0.2:48860"},
		{"--hub", "missing-port"},
		{"--hub", ":48860"},
		{"--hub", "127.0.0.1:0"},
		{"--hub", "127.0.0.1:70000"},
		{"--hub", "127.0.0.1:notaport"},
	}
	for _, args := range invalidCases {
		var stderr bytes.Buffer
		if cfg, ok := parseNodeConnectFlags(args, &stderr); ok {
			t.Fatalf("expected parseNodeConnectFlags(%v) to fail, got %+v", args, cfg)
		}
	}
}
