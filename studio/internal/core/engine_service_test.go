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
		go func() {
			time.Sleep(20 * time.Millisecond)
			os.Exit(137)
		}()
	})
	_ = http.ListenAndServe("127.0.0.1:"+strconv.Itoa(port), mux)
	os.Exit(1)
}

func engineWorkspace(t *testing.T, port int) (root, candidate string) {
	t.Helper()
	root = t.TempDir()
	candidate = filepath.Join(root, "candidates", "c1")
	if err := os.MkdirAll(candidate, 0o755); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	toml := "[engine]\nbinary_path = " + strconv.Quote(binary) + "\nstartup_args = [\"--port\", \"" + strconv.Itoa(port) + "\", \"--host\", \"127.0.0.1\"]\n"
	if err := os.WriteFile(filepath.Join(candidate, "candidate.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, candidate
}

func engineService(t *testing.T, workspace string) *Service {
	t.Helper()
	return engineServiceCtx(t, t.Context(), workspace)
}

func engineServiceCtx(t *testing.T, ctx context.Context, workspace string) *Service {
	t.Helper()
	raw := []byte(`{"workspace_root": ` + strconv.Quote(workspace) + `}`)
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(ctx, Options{SettingsPath: settings, EngineStartTimeout: 3 * time.Second, Execute: func(ctx context.Context, path string, args ...string) (inferyard.Execution, error) {
		if out, ok := version(args); ok {
			return out, nil
		}
		if out, ok := engineFixtureDescription(args); ok {
			return out, nil
		}
		return (inferyard.Client{Path: path}).Exec(ctx, args...)
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.settings.InferyardPath = ptr(os.Args[0])
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return s
}

func pollEngine(t *testing.T, s *Service, want string) EngineState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if state := s.Engine(); state.State == want {
			return state
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("engine never reached %q, now %q", want, s.Engine().State)
	return EngineState{}
}

func freePort(t *testing.T) int {
	t.Helper()
	listen, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listen.Close() }()
	return listen.Addr().(*net.TCPAddr).Port
}

// writeFakeEngineHelper places an executable llama-server binary in dir that
// re-executes this test binary's ENGINE_HELPER mode across Unix and Windows.
func writeFakeEngineHelper(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	helperBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		dst := filepath.Join(dir, "llama-server.exe")
		in, err := os.Open(helperBin)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "runtime-receipt.json"), []byte(`{"schema_version":1,"engine_binary":"llama-server.exe"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return dst
	}
	dst := filepath.Join(dir, "llama-server")
	script := "#!/bin/sh\nexec " + strconv.Quote(helperBin) + " \"$@\"\n"
	if err := os.WriteFile(dst, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func writeDummyCLI(t *testing.T) string {
	t.Helper()
	name := "inferyard"
	if runtime.GOOS == "windows" {
		name = "inferyard.exe"
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func requireSymlink(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) ||
			strings.Contains(strings.ToLower(err.Error()), "required privilege")) {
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
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "binary_path":
			binary, _ = strconv.Unquote(strings.TrimSpace(value))
		case "startup_args":
			_ = json.Unmarshal([]byte(strings.TrimSpace(value)), &argv)
		}
	}
	hash := strings.Repeat("a", 64)
	details := map[string]any{"schema_version": 3, "definition": "engine-description.v1", "adapter": "llama_cpp_b11146_v1", "model_requests_sent": 0,
		"launch":   map[string]any{"kind": "direct_process", "argv": append([]string{binary}, argv...), "working_directory": nil, "environment": nil, "ownership": "operator"},
		"assets":   map[string]any{"engine": map[string]any{"path": binary, "sha256": hash}, "model": map[string]any{"path": "/fixture/model.gguf", "kind": "gguf"}, "template": map[string]any{"path": "/fixture/template.jinja", "sha256": hash}},
		"endpoint": map[string]any{"url": "http://127.0.0.1:8080", "server_pid": 1, "process_start_ticks": 1}, "conditions": map[string]any{"context_size": 4096}, "generation": map[string]any{"max_tokens": 32, "temperature": 0}}
	result, _ := json.Marshal(map[string]any{"command": "config describe", "status": "prepared", "completeness": "complete", "run_id": nil, "evidence_dir": nil, "limitations": []string{}, "details": details})
	return inferyard.Execution{Stdout: result}, true
}
