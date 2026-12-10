package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func startHangingConnectProxy(t *testing.T) (string, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	connected := make(chan string, 8)
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		_ = ln.Close()
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				select {
				case connected <- strings.TrimSpace(line):
				default:
				}
				<-done
			}(conn)
		}
	}()
	return "http://" + ln.Addr().String(), connected
}

func TestW3aModelResolveAndAcquireSIGINTExitCode130(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGINT test")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	proxyURL, connected := startHangingConnectProxy(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":       "1",
		"INFERYARD_NO_SYSTEM_PROXY": "1",
		"HF_ENDPOINT":               "",
	})
	rev := strings.Repeat("a", 40)
	cases := []struct {
		wantCmd string
		args    []string
	}{
		{
			wantCmd: "model resolve",
			args:    []string{"model", "resolve", "--source", "https://huggingface.co/org/repo/blob/main/model.gguf", "--proxy-origin", proxyURL, "--timeout-seconds", "30"},
		},
		{
			wantCmd: "model acquire",
			args:    []string{"model", "acquire", "--source", "https://huggingface.co/org/repo/blob/" + rev + "/model.gguf", "--out", filepath.Join(t.TempDir(), "sigint-out"), "--proxy-origin", proxyURL, "--timeout-seconds", "30"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.wantCmd, func(t *testing.T) {
			cmd := exec.Command(goBin, tc.args...)
			cmd.Dir = root
			cmd.Env = env
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("start %s: %v", tc.wantCmd, err)
			}
			select {
			case <-connected:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("%s did not hit hanging proxy; stderr=%q", tc.wantCmd, stderr.String())
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				_ = cmd.Process.Kill()
				t.Fatalf("send SIGINT to %s: %v", tc.wantCmd, err)
			}
			waitErr := cmd.Wait()
			var exitErr *exec.ExitError
			if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != 130 {
				t.Fatalf("%s exit err=%v (want 130), stdout=%s stderr=%q", tc.wantCmd, waitErr, stdout.String(), stderr.String())
			}
			var payload map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
				t.Fatalf("%s invalid stdout JSON: %v\nraw=%s", tc.wantCmd, err, stdout.String())
			}
			if payload["command"] != tc.wantCmd || payload["status"] != "interrupted" || payload["completeness"] != "incomplete" || payload["details"] != nil {
				t.Fatalf("%s unexpected JSON payload: %+v", tc.wantCmd, payload)
			}
			lims, _ := payload["limitations"].([]any)
			if len(lims) != 1 || lims[0] != "cancelled" {
				t.Fatalf("%s expected limitations=[cancelled], got %+v", tc.wantCmd, payload["limitations"])
			}
			if strings.TrimSpace(stderr.String()) != "cancelled" {
				t.Fatalf("%s expected stderr 'cancelled', got %q", tc.wantCmd, stderr.String())
			}
		})
	}
}

func TestW3aHTTP200BodyIdleTimeoutCLIExitCode2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SSL_CERT_FILE TLS probe requires Unix")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	release := make(chan struct{})
	defer close(release)
	rev := strings.Repeat("b", 40)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "20")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("X"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()

	certPath := filepath.Join(t.TempDir(), "tls-ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":       "1",
		"INFERYARD_NO_SYSTEM_PROXY": "1",
		"HF_ENDPOINT":               srv.URL,
		"SSL_CERT_FILE":             certPath,
	})
	code, outBytes, errBytes := runCLI(
		t, root, env, goBin,
		"model", "acquire",
		"--source", "https://huggingface.co/org/repo/blob/"+rev+"/model.gguf",
		"--out", filepath.Join(t.TempDir(), "idle-timeout-out"),
		"--timeout-seconds", "0.5",
	)
	if code != 2 {
		t.Fatalf("model acquire idle timeout exit=%d (want 2), stdout=%s stderr=%q", code, string(outBytes), string(errBytes))
	}
	var payload map[string]any
	if err := json.Unmarshal(outBytes, &payload); err != nil {
		t.Fatalf("invalid stdout JSON: %v\nraw=%s", err, string(outBytes))
	}
	details, _ := payload["details"].(map[string]any)
	lims, _ := payload["limitations"].([]any)
	if payload["status"] != "blocked" || len(lims) != 1 || lims[0] != "model_acquire_incomplete" ||
		details["failure_stage"] != "download_body" || details["failure_cause"] != "network_timeout" {
		t.Fatalf("unexpected timeout payload: %+v (stderr=%q)", payload, string(errBytes))
	}
}
