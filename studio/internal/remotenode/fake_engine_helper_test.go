package remotenode

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
)

const (
	fakeEngineHelperEnv = "INFERYARD_REMOTENODE_FAKE_ENGINE"
	fakeEngineMetaEnv   = "INFERYARD_REMOTENODE_FAKE_META"
)

func runFakeEngineHelperProcess(mode string) {
	switch mode {
	case "ready":
		serveFakeLlamaHTTP(0, "demo-qwen")
	case "late_model":
		serveFakeLlamaHTTP(time.Second, "late-model")
	case "crash_secrets":
		for idx := 1; idx <= 12; idx++ {
			_, _ = fmt.Fprintf(os.Stderr, "boot line %d\n", idx)
		}
		_, _ = fmt.Fprintln(os.Stderr, "proxy=https://admin:topsecret123@proxy.corp:8080")
		_, _ = fmt.Fprintln(os.Stderr, "\x1b[31mauth Header Bearer sk-secretkey123456 --api-key=mysecretval\x1b[0m")
		_, _ = fmt.Fprintln(os.Stderr, "fatal exit")
		time.Sleep(150 * time.Millisecond)
		os.Exit(2)
	case "timeout_tree":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), sleepHelperEnv+"=1")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		pid := int64(child.Process.Pid)
		ticks, _ := proctree.StartTicks(pid)
		payload, _ := json.Marshal(map[string]any{"pid": pid, "ticks": ticks})
		if meta := strings.TrimSpace(os.Getenv(fakeEngineMetaEnv)); meta != "" {
			_ = os.WriteFile(meta, payload, 0o600)
		}
		time.Sleep(60 * time.Second)
	default:
		os.Exit(2)
	}
}

func serveFakeLlamaHTTP(modelsDelay time.Duration, modelID string) {
	port := 18080
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--port" && i+1 < len(os.Args) {
			if parsed, err := strconv.Atoi(os.Args[i+1]); err == nil && parsed > 0 {
				port = parsed
			}
		}
	}
	started := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		if modelsDelay > 0 && time.Since(started) < modelsDelay {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"id": modelID}},
		})
	})
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		os.Exit(2)
	}
	_ = http.Serve(ln, mux)
}

func writeFakeLlamaWrapper(t *testing.T, mode, metaPath string) string {
	t.Helper()
	binDir := t.TempDir()
	fakeEngine := filepath.Join(binDir, "llama-server")
	selfBin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	script := fmt.Sprintf("#!/bin/sh\n%s=%s %s=%s exec %s \"$@\"\n",
		fakeEngineHelperEnv, shellSingleQuote(mode),
		fakeEngineMetaEnv, shellSingleQuote(metaPath),
		shellSingleQuote(selfBin),
	)
	if err := os.WriteFile(fakeEngine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fakeEngine
}

func writeTestValidCandidateTOML(t *testing.T) (string, string) {
	t.Helper()
	srcCfg := filepath.Clean(filepath.Join("..", "..", "..", "internal", "config", "testdata", "valid.toml"))
	srcBundle, err := filepath.Abs(filepath.Join("..", "..", "..", "benchmarks", "bundles", "zh-smoke.json"))
	if err != nil {
		t.Fatalf("abs bundle: %v", err)
	}
	raw, err := os.ReadFile(srcCfg)
	if err != nil {
		t.Fatalf("read valid.toml fixture at %q: %v", srcCfg, err)
	}
	content := strings.ReplaceAll(string(raw), `../contracts/bundle.valid.json`, filepath.ToSlash(srcBundle))
	content = strings.ReplaceAll(content, `version = "fixture-v1"`, `version = "3.0.0"`)
	outPath := filepath.Join(t.TempDir(), "bench.toml")
	if err := os.WriteFile(outPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return outPath, content
}
