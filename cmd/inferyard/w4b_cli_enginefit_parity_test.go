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

func TestW4bEngineFitServerHelperProcess(t *testing.T) {
	if os.Getenv("GO_W4B_EF_HELPER") != "1" {
		return
	}
	port, engine, served := "0", os.Getenv("GO_W4B_EF_ENGINE"), os.Getenv("GO_W4B_EF_MODEL")
	if engine == "" {
		engine = "llama-cpp"
	}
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
		_, _ = w.Write([]byte(`{"version":"0.8.5"}`))
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte("llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"))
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
	os.Exit(0)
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

func w4bStartLlamaFitServer(t *testing.T, dir, ggufPath, served string) *w4bEFProc {
	t.Helper()
	port := w3bFreePort(t)
	cmd := exec.Command(os.Args[0],
		"-test.run=^TestW4bEngineFitServerHelperProcess$", "--",
		"-m", ggufPath, "--port", strconv.Itoa(port),
	)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO_W4B_EF_HELPER=1", "GO_W4B_EF_ENGINE=llama-cpp", "GO_W4B_EF_MODEL="+served)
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
		t.Fatalf("llama fit server ready failed: line=%q err=%v", line, err)
	}
	return proc
}

const w4bPyFitServerScript = `import http.server, json, os, sys
engine = os.environ["W4B_PY_EF_ENGINE"]
served = os.environ["W4B_PY_EF_MODEL"]
port = int(os.environ["W4B_PY_EF_PORT"])
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        if self.path == "/v1/models":
            body = json.dumps({"data": [{"id": served}]}).encode()
            ctype = "application/json"
        elif self.path == "/version":
            doc = {"engine_fit_protocol": "mlx-lm.v1", "version": "0.22.1"} if engine == "mlx-lm" else {"version": "0.8.5"}
            body = json.dumps(doc).encode()
            ctype = "application/json"
        elif self.path == "/metrics":
            if engine == "mlx-lm":
                body = b"engine_fit:num_requests_running 0\nengine_fit:num_requests_waiting 0\nengine_fit:poisoned 0\n"
            else:
                body = f'vllm:num_requests_running{{model_name="{served}"}} 0\nvllm:num_requests_waiting{{model_name="{served}"}} 0\n'.encode()
            ctype = "text/plain; version=0.0.4"
        else:
            self.send_response(404); self.end_headers(); return
        self.send_response(200); self.send_header("Content-Type", ctype); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def do_POST(self):
        n = int(self.headers.get("Content-Length", "0"))
        if n > 0: self.rfile.read(n)
        if self.path != "/v1/chat/completions":
            self.send_response(404); self.end_headers(); return
        chunks = [
            'data: {"choices":[{"index":0,"delta":{"content":"42"},"finish_reason":null}]}\n\n',
            'data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\n',
            'data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}\n\n',
            'data: [DONE]\n\n',
        ]
        body = "".join(chunks).encode()
        self.send_response(200); self.send_header("Content-Type", "text/event-stream"); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
srv = http.server.ThreadingHTTPServer(("127.0.0.1", port), H)
sys.stdout.write(f"READY {os.getpid()}\n"); sys.stdout.flush()
srv.serve_forever()
`

func w4bStartPyFitServer(t *testing.T, pyExe, dir, engine, modelDir, served string) *w4bEFProc {
	t.Helper()
	port := w3bFreePort(t)
	var scriptPath string
	var args []string
	if engine == "vllm" {
		scriptPath = filepath.Join(dir, "vllm")
		args = []string{scriptPath, "serve", modelDir}
	} else {
		scriptPath = filepath.Join(dir, "mlx_srv.py")
		args = []string{scriptPath, "--model", modelDir}
	}
	if err := os.WriteFile(scriptPath, []byte(w4bPyFitServerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(pyExe, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"W4B_PY_EF_ENGINE="+engine,
		"W4B_PY_EF_MODEL="+served,
		"W4B_PY_EF_PORT="+strconv.Itoa(port),
	)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	proc := &w4bEFProc{cmd: cmd, pid: cmd.Process.Pid, url: fmt.Sprintf("http://127.0.0.1:%d", port)}
	t.Cleanup(proc.stop)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("%s fit server ready failed: line=%q err=%v", engine, line, err)
	}
	return proc
}

func assertW4bEngineFitVerifyBoth(t *testing.T, root, goBin string, env []string, target string) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, "engine-fit", "verify", "--path", target)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, "engine-fit", "verify", "--path", target)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("engine-fit verify %s failed: go=%d (%s) py=%d (%s)", target, goCode, goErr, pyCode, pyErr)
	}
	if canonicalizeJSON(t, "go ef verify", goOut) != canonicalizeJSON(t, "py ef verify", pyOut) {
		t.Fatalf("engine-fit verify %s JSON mismatch:\nGO: %s\nPY: %s", target, goOut, pyOut)
	}
}

func TestW4bEngineFitPlanRunCompareVerifyParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX engine-fit live CLI parity test")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": filepath.Join(tmp, "locks"),
	})

	// 1. Single-GGUF `engine-fit plan` Go vs Python parity + `engine-fit run` + Go/Python `engine-fit verify`.
	ggufPath := filepath.Join(tmp, "demo.gguf")
	w4bWriteMinimalGGUF(t, ggufPath)
	promptsPath := filepath.Join(tmp, "prompts.json")
	promptsRaw, _ := canonicaljson.MarshalCompact([]map[string]any{{"id": "q1", "prompt": "Say 42"}})
	if err := os.WriteFile(promptsPath, promptsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	goGGUFPlan := filepath.Join(tmp, "gguf-plan-go")
	pyGGUFPlan := filepath.Join(tmp, "gguf-plan-py")
	gCode, gOut, gErr := runCLI(t, root, env, goBin,
		"engine-fit", "plan", "--model", ggufPath, "--engines", "llama-cpp",
		"--prompts", promptsPath, "--max-tokens", "16", "--request-timeout", "30",
		"--repetitions", "1", "--skip-memory-stop", "ci diagnostic test", "--out", goGGUFPlan)
	pCode, pOut, pErr := runW2bPythonCLI(t, root, env,
		"engine-fit", "plan", "--model", ggufPath, "--engines", "llama-cpp",
		"--prompts", promptsPath, "--max-tokens", "16", "--request-timeout", "30",
		"--repetitions", "1", "--skip-memory-stop", "ci diagnostic test", "--out", pyGGUFPlan)
	if gCode != 0 || pCode != 0 {
		t.Fatalf("engine-fit plan failed: go=%d (%s) py=%d (%s)", gCode, gErr, pCode, pErr)
	}
	if normalizeInitEnvelope(t, "go ef plan", gOut, goGGUFPlan) != normalizeInitEnvelope(t, "py ef plan", pOut, pyGGUFPlan) {
		t.Fatalf("engine-fit plan mismatch:\nGO: %s\nPY: %s", gOut, pOut)
	}
	assertW4aVerifyBoth(t, root, goBin, env, goGGUFPlan, "validated")

	llamaSrv := w4bStartLlamaFitServer(t, tmp, ggufPath, "demo-gguf")
	llamaRunDir := filepath.Join(tmp, "run-llama")
	lrCode, lrOut, lrErr := runCLI(t, root, env, goBin,
		"engine-fit", "run", "--plan", filepath.Join(goGGUFPlan, "plan.json"), "--engine", "llama-cpp",
		"--endpoint-url", llamaSrv.url, "--server-pid", strconv.Itoa(llamaSrv.pid),
		"--served-model", "demo-gguf", "--out", llamaRunDir)
	if lrCode != 0 {
		t.Fatalf("engine-fit run (llama-cpp) failed: code=%d stderr=%s stdout=%s", lrCode, lrErr, lrOut)
	}
	llamaSrv.stop()
	assertW4bEngineFitVerifyBoth(t, root, goBin, env, llamaRunDir)

	// 2. Two-engine directory plan + run + compare + verify (on macOS with vllm + mlx-lm).
	pyExe, ok := w2bPythonExe(t, root)
	if runtime.GOOS != "darwin" || !ok {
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
	vllmSrv := w4bStartPyFitServer(t, pyExe, tmp, "vllm", modelDir, "demo-dir")
	vllmRun := filepath.Join(tmp, "run-vllm")
	vc, vo, ve := runCLI(t, root, env, goBin,
		"engine-fit", "run", "--plan", dirPlanFile, "--engine", "vllm",
		"--endpoint-url", vllmSrv.url, "--server-pid", strconv.Itoa(vllmSrv.pid),
		"--served-model", "demo-dir", "--out", vllmRun)
	vllmSrv.stop()
	if vc != 0 {
		t.Fatalf("engine-fit run (vllm) failed: code=%d stderr=%s stdout=%s", vc, ve, vo)
	}

	mlxSrv := w4bStartPyFitServer(t, pyExe, tmp, "mlx-lm", modelDir, "demo-dir")
	mlxRun := filepath.Join(tmp, "run-mlx")
	mc, mo, me := runCLI(t, root, env, goBin,
		"engine-fit", "run", "--plan", dirPlanFile, "--engine", "mlx-lm",
		"--endpoint-url", mlxSrv.url, "--server-pid", strconv.Itoa(mlxSrv.pid),
		"--served-model", "demo-dir", "--out", mlxRun)
	mlxSrv.stop()
	if mc != 0 {
		t.Fatalf("engine-fit run (mlx-lm) failed: code=%d stderr=%s stdout=%s", mc, me, mo)
	}
	assertW4bEngineFitVerifyBoth(t, root, goBin, env, vllmRun)
	assertW4bEngineFitVerifyBoth(t, root, goBin, env, mlxRun)

	// Compare both runs with BOTH Go & Python CLI and cross-verify via `engine-fit verify`.
	goCmpDir := filepath.Join(tmp, "cmp-go")
	pyCmpDir := filepath.Join(tmp, "cmp-py")
	gc, goCmpOut, ge := runCLI(t, root, env, goBin, "engine-fit", "compare", "--runs", vllmRun, mlxRun, "--out", goCmpDir)
	pc, pyCmpOut, pe := runW2bPythonCLI(t, root, env, "engine-fit", "compare", "--runs", vllmRun, mlxRun, "--out", pyCmpDir)
	if gc != 0 || pc != 0 {
		t.Fatalf("engine-fit compare failed: go=%d (%s) py=%d (%s)", gc, ge, pc, pe)
	}
	if normalizeInitEnvelope(t, "go ef cmp", goCmpOut, goCmpDir) != normalizeInitEnvelope(t, "py ef cmp", pyCmpOut, pyCmpDir) {
		t.Fatalf("engine-fit compare mismatch:\nGO: %s\nPY: %s", goCmpOut, pyCmpOut)
	}
	assertW4bEngineFitVerifyBoth(t, root, goBin, env, goCmpDir)
}
