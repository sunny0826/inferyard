package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestMain(m *testing.M) {
	if os.Getenv("GO_W4B_EF_HELPER") == "1" {
		runW4bEngineFitHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runW4bEngineFitHelper() {
	port := os.Getenv("GO_W4B_EF_PORT")
	if port == "" {
		port = "0"
	}
	engine := os.Getenv("GO_W4B_EF_ENGINE")
	if engine == "" {
		engine = "llama-cpp"
	}
	served := os.Getenv("GO_W4B_EF_MODEL")
	if served == "" {
		served = "demo-fit-model"
	}
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = ln.Close() }()

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": served}}})
	})
	mux.HandleFunc("/props", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"build_info":"b11146-7fe450e19"}`))
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if engine == "mlx-lm" {
			_, _ = w.Write([]byte(`{"engine_fit_protocol":"mlx-lm.v1","version":"0.22.1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.8.5"}`))
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		switch engine {
		case "mlx-lm":
			_, _ = w.Write([]byte("engine_fit:num_requests_running 0\nengine_fit:num_requests_waiting 0\nengine_fit:poisoned 0\n"))
		case "vllm":
			_, _ = fmt.Fprintf(w, "vllm:num_requests_running{model_name=%q} 0\nvllm:num_requests_waiting{model_name=%q} 0\n", served, served)
		default:
			_, _ = w.Write([]byte("llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"))
		}
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"index":0,"delta":{"content":"42"},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if fl != nil {
				fl.Flush()
			}
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	_, _ = fmt.Printf("READY %d\n", os.Getpid())
	_, _ = io.ReadAll(os.Stdin)
	_ = srv.Close()
}

func w4bWriteMinimalGGUF(t *testing.T, p string) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	k, v := "general.architecture", "llama"
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
	buf.WriteString(k)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(v)))
	buf.WriteString(v)
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

type w4bEFProc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	pid   int
	url   string
}

func (p *w4bEFProc) stop() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
}

func w4bStartFitServer(t *testing.T, dir, engine, modelTarget, served string) *w4bEFProc {
	t.Helper()
	port := w3bFreePort(t)
	var args []string
	switch engine {
	case "llama-cpp":
		args = []string{"-m", modelTarget, "--port", strconv.Itoa(port)}
	case "vllm":
		args = []string{"serve", modelTarget}
	case "mlx-lm":
		scriptPath := filepath.Join(dir, "mlx_srv.py")
		if err := os.WriteFile(scriptPath, []byte("# fixture mlx entrypoint\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args = []string{scriptPath, "--model", modelTarget}
	default:
		t.Fatalf("unsupported fit helper engine %q", engine)
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GO_W4B_EF_HELPER=1",
		"GO_W4B_EF_ENGINE="+engine,
		"GO_W4B_EF_MODEL="+served,
		"GO_W4B_EF_PORT="+strconv.Itoa(port),
	)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	proc := &w4bEFProc{cmd: cmd, stdin: in, pid: cmd.Process.Pid, url: fmt.Sprintf("http://127.0.0.1:%d", port)}
	t.Cleanup(proc.stop)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("%s fit server ready failed: line=%q err=%v", engine, line, err)
	}
	return proc
}

func assertW4bEngineFitVerify(t *testing.T, root, goBin string, env []string, target string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, "engine-fit", "verify", "--path", target)
	if goCode != 0 {
		t.Fatalf("engine-fit verify %s failed: code=%d (%s) out=%s", target, goCode, goErr, goOut)
	}
	_ = canonicalizeJSON(t, "ef verify "+target, goOut)
}

func TestW4bEngineFitPlanRunCompareVerify(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX engine-fit live CLI test")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": filepath.Join(tmp, "locks"),
	})

	// 1. Single-GGUF `engine-fit plan` + `engine-fit run` + `verify` + `engine-fit verify`.
	ggufPath := filepath.Join(tmp, "demo.gguf")
	w4bWriteMinimalGGUF(t, ggufPath)
	promptsPath := filepath.Join(tmp, "prompts.json")
	promptsRaw, _ := canonicaljson.MarshalCompact([]map[string]any{{"id": "q1", "prompt": "Say 42"}})
	if err := os.WriteFile(promptsPath, promptsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	goGGUFPlan := filepath.Join(tmp, "gguf-plan-go")
	gCode, gOut, gErr := runCLI(t, root, env, goBin,
		"engine-fit", "plan", "--model", ggufPath, "--engines", "llama-cpp",
		"--prompts", promptsPath, "--max-tokens", "16", "--request-timeout", "30",
		"--repetitions", "1", "--skip-memory-stop", "ci diagnostic test", "--out", goGGUFPlan)
	if gCode != 0 {
		t.Fatalf("engine-fit plan failed: code=%d (%s) out=%s", gCode, gErr, gOut)
	}
	assertW4aVerify(t, root, goBin, env, goGGUFPlan, "validated")

	llamaSrv := w4bStartFitServer(t, tmp, "llama-cpp", ggufPath, "demo-gguf")
	llamaRunDir := filepath.Join(tmp, "run-llama")
	lrCode, lrOut, lrErr := runCLI(t, root, env, goBin,
		"engine-fit", "run", "--plan", filepath.Join(goGGUFPlan, "plan.json"), "--engine", "llama-cpp",
		"--endpoint-url", llamaSrv.url, "--server-pid", strconv.Itoa(llamaSrv.pid),
		"--served-model", "demo-gguf", "--out", llamaRunDir)
	llamaSrv.stop()
	if lrCode != 0 {
		t.Fatalf("engine-fit run (llama-cpp) failed: code=%d stderr=%s stdout=%s", lrCode, lrErr, lrOut)
	}
	assertW4bEngineFitVerify(t, root, goBin, env, llamaRunDir)

	// 2. Two-engine directory plan + run + compare + verify (vllm + mlx-lm).
	if runtime.GOOS != "darwin" {
		return
	}
	modelDir := filepath.Join(tmp, "dir-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "config.json"), []byte(`{"model_type":"qwen2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "weights.safetensors"), []byte("weights-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirPlan := filepath.Join(tmp, "dir-plan")
	dpCode, dpOut, dpErr := runCLI(t, root, env, goBin,
		"engine-fit", "plan", "--model", modelDir, "--engines", "vllm", "mlx-lm",
		"--prompts", promptsPath, "--max-tokens", "16", "--skip-memory-stop", "ci compare test", "--out", dirPlan)
	if dpCode != 0 {
		t.Fatalf("dir engine-fit plan failed: code=%d stderr=%s stdout=%s", dpCode, dpErr, dpOut)
	}

	dirPlanFile := filepath.Join(dirPlan, "plan.json")
	vllmSrv := w4bStartFitServer(t, tmp, "vllm", modelDir, "demo-dir")
	vllmRun := filepath.Join(tmp, "run-vllm")
	vc, vo, ve := runCLI(t, root, env, goBin,
		"engine-fit", "run", "--plan", dirPlanFile, "--engine", "vllm",
		"--endpoint-url", vllmSrv.url, "--server-pid", strconv.Itoa(vllmSrv.pid),
		"--served-model", "demo-dir", "--out", vllmRun)
	vllmSrv.stop()
	if vc != 0 {
		t.Fatalf("engine-fit run (vllm) failed: code=%d stderr=%s stdout=%s", vc, ve, vo)
	}

	mlxSrv := w4bStartFitServer(t, tmp, "mlx-lm", modelDir, "demo-dir")
	mlxRun := filepath.Join(tmp, "run-mlx")
	mc, mo, me := runCLI(t, root, env, goBin,
		"engine-fit", "run", "--plan", dirPlanFile, "--engine", "mlx-lm",
		"--endpoint-url", mlxSrv.url, "--server-pid", strconv.Itoa(mlxSrv.pid),
		"--served-model", "demo-dir", "--out", mlxRun)
	mlxSrv.stop()
	if mc != 0 {
		t.Fatalf("engine-fit run (mlx-lm) failed: code=%d stderr=%s stdout=%s", mc, me, mo)
	}
	assertW4bEngineFitVerify(t, root, goBin, env, vllmRun)
	assertW4bEngineFitVerify(t, root, goBin, env, mlxRun)

	// Compare both runs and verify via `engine-fit verify`.
	goCmpDir := filepath.Join(tmp, "cmp-go")
	gc, goCmpOut, ge := runCLI(t, root, env, goBin, "engine-fit", "compare", "--runs", vllmRun, mlxRun, "--out", goCmpDir)
	if gc != 0 {
		t.Fatalf("engine-fit compare failed: code=%d (%s) out=%s", gc, ge, goCmpOut)
	}
	cmpDoc := decodeJSONMap(t, "engine-fit compare", goCmpOut)
	if cmpDoc["command"] != "engine-fit compare" || cmpDoc["status"] != "compared" {
		t.Fatalf("unexpected engine-fit compare envelope: %s", goCmpOut)
	}
	assertW4bEngineFitVerify(t, root, goBin, env, goCmpDir)
}
