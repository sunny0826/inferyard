package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "local-queue-helper" {
		runLocalQueueHelper(os.Args[2:])
		return
	}
	if os.Getenv("ENGINE_HELPER") == "1" {
		if len(os.Args) > 1 && os.Args[1] == "run" {
			runDrainingHelper()
			return
		}
		runEngineHelper(os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

func runEngineHelper(args []string) {
	ignoreHelperTermination()
	if os.Getenv("ENGINE_HELPER_EXIT") == "1" {
		if msg := os.Getenv("ENGINE_HELPER_CRASH_LOG"); msg != "" {
			_, _ = os.Stderr.WriteString(msg)
		}
		os.Exit(3)
	}
	_, port := startupAddress(args)
	if port <= 0 {
		os.Exit(2)
	}
	if bootLog := os.Getenv("ENGINE_HELPER_BOOT_LOG"); bootLog != "" {
		_, _ = os.Stderr.WriteString(bootLog)
	}
	delay, _ := strconv.Atoi(os.Getenv("ENGINE_HELPER_DELAY_MS"))
	hangMs, _ := strconv.Atoi(os.Getenv("ENGINE_HELPER_HEALTH_HANG_MS"))
	signalFile := os.Getenv("ENGINE_HELPER_HEALTH_SIGNAL_FILE")
	var signalOnce sync.Once
	started := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if hangMs > 0 {
			if signalFile != "" {
				signalOnce.Do(func() { _ = os.WriteFile(signalFile, []byte("1"), 0o600) })
			}
			timer := time.NewTimer(time.Duration(hangMs) * time.Millisecond)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				return
			}
		}
		if os.Getenv("ENGINE_HELPER_NOREADY") == "1" || time.Since(started) < time.Duration(delay)*time.Millisecond {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		if body := os.Getenv("ENGINE_HELPER_HEALTH_BODY"); body != "" {
			_, _ = w.Write([]byte(body))
		}
	})
	mux.HandleFunc("/crash", func(w http.ResponseWriter, r *http.Request) {
		if msg := r.URL.Query().Get("msg"); msg != "" {
			_, _ = os.Stderr.WriteString(msg)
		}
		w.WriteHeader(http.StatusOK)
		go func() { time.Sleep(20 * time.Millisecond); os.Exit(137) }()
	})
	_ = http.ListenAndServe("127.0.0.1:"+strconv.Itoa(port), mux)
	os.Exit(1)
}

func engineWorkspace(t *testing.T, port int) (root, candidate string) {
	t.Helper()
	root = t.TempDir()
	candidate = filepath.Join(root, "candidates", "c1")
	binary, err := os.Executable()
	must(t, err)
	toml := "[engine]\nbinary_path = " + strconv.Quote(binary) + "\nstartup_args = [\"--port\", \"" + strconv.Itoa(port) + "\", \"--host\", \"127.0.0.1\"]\n"
	mustWriteFile(t, filepath.Join(candidate, "candidate.toml"), []byte(toml), 0o600)
	return root, candidate
}

func engineService(t *testing.T, workspace string) *Service {
	t.Helper()
	return engineServiceCtx(t, t.Context(), workspace)
}

func engineServiceCtx(t *testing.T, ctx context.Context, workspace string) *Service {
	t.Helper()
	settings := filepath.Join(t.TempDir(), "settings.json")
	mustWriteFile(t, settings, []byte(`{"workspace_root": `+strconv.Quote(workspace)+`}`), 0o600)
	s, err := New(ctx, Options{SettingsPath: settings, EngineStartTimeout: 3 * time.Second, Execute: func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		if out, ok := cliVersionReply(args); ok {
			return out, nil
		}
		if out, ok := engineFixtureDescription(args); ok {
			return out, nil
		}
		return (inferyard.Client{Path: path}).Exec(ctx, args...)
	}})
	must(t, err)
	s.settings.InferyardPath = ptr(os.Args[0])
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := s.Shutdown(c); err != nil {
			t.Error(err)
		}
	})
	return s
}

func pollEngine(t *testing.T, s *Service, want string) EngineState {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if state := s.Engine(); state.State == want {
			return state
		}
	}
	t.Fatalf("engine never reached %q, now %q", want, s.Engine().State)
	return EngineState{}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

func writeFakeEngineHelper(t *testing.T, dir string) string {
	t.Helper()
	mustMkdir(t, dir)
	helperBin, err := os.Executable()
	must(t, err)
	if runtime.GOOS == "windows" {
		dst := filepath.Join(dir, "llama-server.exe")
		in, err := os.Open(helperBin)
		must(t, err)
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		must(t, err)
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		must(t, copyErr)
		must(t, closeErr)
		mustWriteFile(t, filepath.Join(dir, "runtime-receipt.json"), []byte(`{"schema_version":1,"engine_binary":"llama-server.exe"}`), 0o600)
		return dst
	}
	dst := filepath.Join(dir, "llama-server")
	mustWriteFile(t, dst, []byte("#!/bin/sh\nexec "+strconv.Quote(helperBin)+" \"$@\"\n"), 0o755)
	return dst
}

func writeDummyCLI(t *testing.T) string {
	t.Helper()
	name := "inferyard"
	if runtime.GOOS == "windows" {
		name = "inferyard.exe"
	}
	p := filepath.Join(t.TempDir(), name)
	mustWriteFile(t, p, []byte("#!/bin/sh\n"), 0o755)
	return p
}

func requireSymlink(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "required privilege")) {
			t.Skipf("symlink privilege unavailable on windows: %v", err)
		}
		t.Fatal(err)
	}
}

func engineFixtureDescription(args []string) (inferyard.Execution, bool) {
	if len(args) != 4 || args[0] != "config" || args[1] != "describe" || args[2] != "--candidate" {
		return inferyard.Execution{}, false
	}
	raw, err := os.ReadFile(args[3])
	if err != nil {
		return inferyard.Execution{ExitCode: 2}, true
	}
	var binary string
	var argv []string
	for _, line := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			switch strings.TrimSpace(k) {
			case "binary_path":
				binary, _ = strconv.Unquote(strings.TrimSpace(v))
			case "startup_args":
				_ = json.Unmarshal([]byte(strings.TrimSpace(v)), &argv)
			}
		}
	}
	hash := strings.Repeat("a", 64)
	details := map[string]any{
		"schema_version": 3, "definition": "engine-description.v1", "adapter": "llama_cpp_b11146_v1", "model_requests_sent": 0,
		"launch":   map[string]any{"kind": "direct_process", "argv": append([]string{binary}, argv...), "working_directory": nil, "environment": nil, "ownership": "operator"},
		"assets":   map[string]any{"engine": map[string]any{"path": binary, "sha256": hash}, "model": map[string]any{"path": "/fixture/model.gguf", "kind": "gguf"}, "template": map[string]any{"path": "/fixture/template.jinja", "sha256": hash}},
		"endpoint": map[string]any{"url": "http://127.0.0.1:8080", "server_pid": 1, "process_start_ticks": 1}, "conditions": map[string]any{"context_size": 4096}, "generation": map[string]any{"max_tokens": 32, "temperature": 0},
	}
	return cliJSONExec(0, "config describe", "prepared", "complete", nil, details), true
}
