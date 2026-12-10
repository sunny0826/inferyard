package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func TestW4aFakeServerHelperProcess(t *testing.T) {
	if os.Getenv("GO_W4A_SERVER_HELPER") != "1" {
		return
	}
	port, modelPath, stallMarker := "0", "", os.Getenv("GO_W4A_STALL_MARKER")
	stallPrompt := os.Getenv("GO_W4A_STALL_PROMPT")
	for i := 1; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--port":
			if i+1 < len(os.Args) {
				port = os.Args[i+1]
			}
		case "-m", "--model":
			if i+1 < len(os.Args) {
				modelPath = os.Args[i+1]
			}
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = ln.Close() }()

	answers := map[string]string{
		"计算1+1米": "2米",
		"计算2+2米": "4米",
		"请回答北京":  "北京",
		"准备就绪":   "准备就绪",
	}
	var mu sync.Mutex
	stalledOnce := false
	mux := http.NewServeMux()
	mux.HandleFunc("/props", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"build_info": evidence.PrismBuild, "total_slots": 1, "model_path": modelPath,
			"chat_template": "{{ messages }}", "default_generation_settings": map[string]any{"n_ctx": 4096},
		})
	})
	mux.HandleFunc("/slots", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]any{map[string]any{
			"id": 0, "is_processing": false,
			"params": map[string]any{
				"seed": 42, "temperature": 0.0, "top_k": 40, "top_p": 1.0,
				"min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0,
				"max_tokens": 64, "ignore_eos": false,
			},
		}})
	})
	mux.HandleFunc("/apply-template", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := "rendered"
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				if c, ok := m["content"].(string); ok {
					prompt = "rendered:" + c
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": prompt})
	})
	mux.HandleFunc("/tokenize", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tokens": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		prompt := ""
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				prompt, _ = m["content"].(string)
			}
		}
		mu.Lock()
		shouldStall := stallPrompt != "" && prompt == stallPrompt && !stalledOnce
		if shouldStall {
			stalledOnce = true
		}
		mu.Unlock()
		if shouldStall {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"},\"finish_reason\":null}]}\n\n"))
			if fl != nil {
				fl.Flush()
			}
			if stallMarker != "" {
				_ = os.WriteFile(stallMarker, []byte("stalled\n"), 0o600)
			}
			<-r.Context().Done()
			return
		}
		ans := answers[prompt]
		if ans == "" {
			ans = "2米"
		}
		timings := map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 10.0, "predicted_n": 4, "predicted_ms": 20.0}
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			chunks := []map[string]any{
				{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": ans}, "finish_reason": nil}}},
				{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "timings": timings},
				{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}},
			}
			for _, ch := range chunks {
				b, _ := json.Marshal(ch)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				if fl != nil {
					fl.Flush()
				}
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": ans}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 4},
			"timings": timings,
		})
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	_, _ = fmt.Printf("READY %d\n", os.Getpid())
	_, _ = io.ReadAll(os.Stdin)
	_ = srv.Close()
	os.Exit(0)
}

type w4aLiveServer struct {
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	pid         int
	ticks       int64
	port        int
	url         string
	startupArgs []string
	stopped     bool
}

func (s *w4aLiveServer) stop() {
	if s.stopped {
		return
	}
	s.stopped = true
	_ = s.stdin.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	_ = s.cmd.Wait()
}

func w4aStartFakeServer(t *testing.T, dir, modelPath, stallPrompt, stallMarker string) *w4aLiveServer {
	t.Helper()
	port := w3bFreePort(t)
	args := []string{
		"-test.run=^TestW4aFakeServerHelperProcess$", "--",
		"-m", modelPath, "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"-ngl", "0", "-t", "4", "-tb", "8", "--reasoning", "off",
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GO_W4A_SERVER_HELPER=1",
		"GO_W4A_STALL_PROMPT="+stallPrompt,
		"GO_W4A_STALL_MARKER="+stallMarker,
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
		t.Fatalf("start fake server: %v", err)
	}
	ls := &w4aLiveServer{
		cmd: cmd, stdin: in, pid: cmd.Process.Pid, port: port,
		url: fmt.Sprintf("http://127.0.0.1:%d", port), startupArgs: args,
	}
	t.Cleanup(ls.stop)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("fake server ready failed: line=%q err=%v", line, err)
	}
	ticks, err := platforms.ProcessStartTicks(ls.pid)
	if err != nil || ticks <= 0 {
		t.Fatalf("ProcessStartTicks(%d) failed: ticks=%d err=%v", ls.pid, ticks, err)
	}
	ls.ticks = ticks
	return ls
}

func w4aWriteLivePrismConfig(t *testing.T, dir, cfgName, modelPath, tmplPath, bundlePath, outDir string, srv *w4aLiveServer) (string, string) {
	t.Helper()
	exeResolved, err := evidence.ResolvePath(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	exeID, err := config.HashFile(context.Background(), exeResolved, "")
	if err != nil {
		t.Fatal(err)
	}
	tmplRaw, err := os.ReadFile(tmplPath)
	if err != nil {
		t.Fatal(err)
	}
	envSnap, err := platforms.EnvironmentSnapshot(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	acOnline := true
	if v, ok := envSnap["ac_online"].(bool); ok {
		acOnline = v
	}
	startupAny := make([]any, len(srv.startupArgs))
	for i, a := range srv.startupArgs {
		startupAny[i] = a
	}
	cfg := map[string]any{
		"schema_version": int64(3),
		"device":         map[string]any{"id": "W4A-LIVE-HOST", "client_position": "same_host_native"},
		"endpoint":       map[string]any{"url": srv.url, "server_pid": int64(srv.pid), "process_start_ticks": srv.ticks},
		"model": map[string]any{
			"display_name": "demo-prism-w4a", "repo": "test/demo", "revision": "v1", "packing": "Q4_K_M",
			"local_path": modelPath, "template_path": tmplPath, "template_sha256": evidence.SHA256Bytes(tmplRaw),
		},
		"engine": map[string]any{
			"adapter": adapters.PrismAdapterID, "release": "prism-" + evidence.PrismBuild, "backend": "cpu",
			"binary_path": exeResolved, "binary_sha256": exeID.SHA256, "startup_args": startupAny,
		},
		"conditions": map[string]any{
			"context_size": int64(4096), "threads": int64(4), "threads_batch": int64(8), "slots": int64(1),
			"cache_policy": "disabled", "model_loaded": true, "ac_online": acOnline,
			"profile": "unknown", "governor": "unknown", "epp": "unknown", "background_load": "synthetic",
			"allow_unknown_environment": true,
			"environment_admission": map[string]any{
				"definition":      "environment-admission.v2",
				"required_fields": []any{},
			},
		},
		"generation": map[string]any{
			"seed": int64(42), "seed_support": "supported", "temperature": 0.0, "top_k": int64(40),
			"top_p": 1.0, "min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0,
			"max_tokens": int64(64), "reasoning_mode": "off", "stop": []any{},
		},
		"execution": map[string]any{
			"concurrency": int64(1), "repeats": int64(1), "order": "fixed", "timeout_seconds": int64(30),
			"warmup_count": int64(0), "warmup_prompt": "准备就绪", "probe_prompt": "请回答北京", "idle_wait_seconds": int64(5),
		},
		"telemetry": map[string]any{
			"interval_ms": int64(50), "baseline_seconds": int64(0),
			"system_memory_required": true, "service_rss_required": false, "window_definition": "v1",
		},
		"evidence": map[string]any{"parameter_evidence": []any{}, "service_evidence": []any{}},
		"output":   map[string]any{"root": outDir, "min_disk_bytes": int64(5 << 30), "min_available_memory_bytes": int64(1 << 30)},
		"bundle":   map[string]any{"path": bundlePath, "version": "3.1.0"},
	}
	rendered, err := config.RenderTOML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, cfgName)
	if err := os.WriteFile(p, []byte(rendered), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, evidence.SHA256Bytes([]byte(rendered))
}

func w4aWriteLiveAssets(t *testing.T, dir string) (modelPath, tmplPath, bundlePath, bundleSHA string) {
	t.Helper()
	modelPath = filepath.Join(dir, "model.gguf")
	tmplPath = filepath.Join(dir, "chat.jinja")
	if err := os.WriteFile(modelPath, []byte("gguf-live-w4a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmplPath, []byte("{{ messages }}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bundleDoc := map[string]any{
		"schema_version": int64(3), "bundle_id": "w4a-live-v3", "version": "3.1.0",
		"language": "zh-CN", "task_protocol": "quality", "license_note": "synthetic w4a test",
		"answer_policy": map[string]any{
			"ignore_empty_lines": true, "instruction_newlines": "crlf_to_lf",
			"reasoning": "separate_channel_excluded_content_unchanged", "strip_line_edges": true, "unicode_normalization": "none",
		},
		"cases": []any{
			map[string]any{
				"case_id": "math-01", "category": "math", "prompt": "计算1+1米", "reference_answer": "2米",
				"rules": map[string]any{"expected": 2, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0},
			},
			map[string]any{
				"case_id": "math-02", "category": "math", "prompt": "计算2+2米", "reference_answer": "4米",
				"rules": map[string]any{"expected": 4, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0},
			},
		},
	}
	bRaw, err := canonicaljson.MarshalCompact(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath = filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(bundlePath, bRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	return modelPath, tmplPath, bundlePath, evidence.SHA256Bytes(bRaw)
}

func assertW4aVerifyBoth(t *testing.T, root, goBin string, env []string, target, wantStatus string) {
	t.Helper()
	for _, tc := range []struct {
		name string
		run  func() (int, []byte, []byte)
	}{
		{"go", func() (int, []byte, []byte) { return runCLI(t, root, env, goBin, "verify", "--path", target) }},
		{"py", func() (int, []byte, []byte) { return runW2bPythonCLI(t, root, env, "verify", "--path", target) }},
	} {
		code, out, stderr := tc.run()
		if code != 0 {
			t.Fatalf("%s verify %s failed: exit=%d stderr=%s stdout=%s", tc.name, target, code, stderr, out)
		}
		var doc struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(out, &doc); err != nil || doc.Status != wantStatus {
			t.Fatalf("%s verify %s status=%q want %q: %s", tc.name, target, doc.Status, wantStatus, out)
		}
	}
}
