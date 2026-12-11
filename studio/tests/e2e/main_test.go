package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const fakeEngineModeMarker = ".inferyard-fake-mode"

type fakeServerOpts struct {
	host, port, modelPath, alias, tmplFile string
	nCtx                                   int64
}

func parseFakeServerOpts(args []string, defaultPort string, defaultCtx int64) fakeServerOpts {
	o := fakeServerOpts{host: "127.0.0.1", port: defaultPort, nCtx: defaultCtx}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--host":
			o.host, i = args[i+1], i+1
		case "--port":
			o.port, i = args[i+1], i+1
		case "-m", "--model":
			o.modelPath, i = args[i+1], i+1
		case "--alias", "--served-model-name":
			o.alias, i = args[i+1], i+1
		case "-c", "--ctx-size", "--context-length", "--max-model-len":
			o.nCtx, _ = strconv.ParseInt(args[i+1], 10, 64)
			i++
		case "--chat-template-file":
			o.tmplFile, i = args[i+1], i+1
		}
	}
	return o
}

func fakeModeBesideExecutable() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), fakeEngineModeMarker))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func stageFakeEngineBinary(t *testing.T, dst, mode string) {
	t.Helper()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copyExecutableFile(t, testBin, dst)
	if err := os.WriteFile(filepath.Join(filepath.Dir(dst), fakeEngineModeMarker), []byte(mode+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("INFERYARD_E2E_ECHO") == "1" {
		serveRemoteNodeEchoServer()
		return
	}
	args := os.Args[1:]
	sidecarMode := fakeModeBesideExecutable()
	if sidecarMode == "node" || os.Getenv("INFERYARD_E2E_NODE_FAKE") == "1" {
		serveNodeFakeEngine(args)
		return
	}
	if sidecarMode == "standalone" || os.Getenv("INFERYARD_E2E_STANDALONE_FAKE") == "1" {
		serveStandaloneFakeEngine(args)
		return
	}
	for i, a := range args {
		if a == "--params-file" && i+1 < len(args) {
			serveFakeEngine(args[i+1])
			return
		}
	}
	code := m.Run()
	cleanupSharedInferyarddBinary()
	cleanupSharedCLIBinary()
	os.Exit(code)
}

func serveStandaloneFakeEngine(args []string) {
	if slices.Contains(args, "--version") {
		fmt.Println("version: 10743 (adfffbe41)")
		os.Exit(0)
	}
	o := parseFakeServerOpts(args, "", 0)
	if o.alias == "" && o.modelPath != "" {
		o.alias = filepath.Base(o.modelPath)
	}
	if o.port == "" || o.modelPath == "" || o.nCtx <= 0 {
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"data": []map[string]any{{"id": o.alias, "object": "model"}}})
	})
	mux.HandleFunc("/props", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"model_path":                  o.modelPath,
			"default_generation_settings": map[string]any{"n_ctx": o.nCtx},
		})
	})
	_ = http.ListenAndServe(o.host+":"+o.port, mux)
	os.Exit(1)
}
