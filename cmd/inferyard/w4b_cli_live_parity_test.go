package main

import (
	"bufio"
	"bytes"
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
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func TestW4bPrismLiveHelperProcess(t *testing.T) {
	if os.Getenv("GO_W4B_PRISM_HELPER") != "1" {
		return
	}
	port, modelPath := "0", ""
	holdCancel := os.Getenv("GO_W4B_HOLD_CANCEL") == "1"
	buildInfo := os.Getenv("GO_W4B_BUILD_INFO")
	if buildInfo == "" {
		buildInfo = evidence.PrismBuild
	}
	slots := 1
	if v, err := strconv.Atoi(os.Getenv("GO_W4B_SLOTS")); err == nil && v > 0 {
		slots = v
	}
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

	busy := make([]atomic.Bool, slots)
	answers := map[string]string{
		"计算1+1米": "2米",
		"计算2+2米": "4米",
		"请回答北京":  "北京",
		"准备就绪":   "准备就绪",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/props", func(w http.ResponseWriter, _ *http.Request) {
		chatTpl := "{{ messages }}\n"
		if buildInfo == evidence.PrismBuild {
			chatTpl = "{{ messages }}"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"build_info": buildInfo, "total_slots": slots, "endpoint_slots": true,
			"model_path": modelPath, "chat_template": chatTpl,
			"default_generation_settings": map[string]any{"n_ctx": 4096},
		})
	})
	mux.HandleFunc("/slots", func(w http.ResponseWriter, _ *http.Request) {
		rows := make([]map[string]any, slots)
		params := map[string]any{
			"seed": 42, "temperature": 0.0, "top_k": 40, "top_p": 1.0,
			"min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0,
			"max_tokens": 64, "n_predict": 64, "stop": []any{}, "ignore_eos": false,
		}
		for i := 0; i < slots; i++ {
			rows[i] = map[string]any{"id": i, "is_processing": busy[i].Load(), "params": params}
		}
		_ = json.NewEncoder(w).Encode(rows)
	})
	mux.HandleFunc("/apply-template", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := "rendered"
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				if c, ok := m["content"].(string); ok {
					prompt = "<bos>" + c + "<eos>"
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": prompt})
	})
	mux.HandleFunc("/tokenize", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		content, _ := req["content"].(string)
		n := 10 + 3*strings.Count(content, "pad ")
		toks := make([]int, n)
		for i := range toks {
			toks[i] = i + 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tokens": toks})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		slot := 0
		if f, ok := body["id_slot"].(float64); ok && int(f) >= 0 && int(f) < slots {
			slot = int(f)
		}
		busy[slot].Store(true)
		defer busy[slot].Store(false)
		stream, _ := body["stream"].(bool)
		if stream && holdCancel {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		prompt := ""
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				prompt, _ = m["content"].(string)
			}
		}
		ans := answers[prompt]
		if ans == "" {
			ans = "2米"
		}
		timings := map[string]any{"cache_n": 0, "prompt_n": 10, "prompt_ms": 5.0, "predicted_n": 4, "predicted_ms": 10.0}
		if stream {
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

func w4bStartPrismServer(t *testing.T, dir, modelPath, buildInfo string, slots int, holdCancel bool) *w4aLiveServer {
	t.Helper()
	port := w3bFreePort(t)
	args := []string{
		"-test.run=^TestW4bPrismLiveHelperProcess$", "--",
		"-m", modelPath, "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"-ngl", "0", "-t", "4", "-tb", "8", "--reasoning", "off",
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	holdFlag := "0"
	if holdCancel {
		holdFlag = "1"
	}
	cmd.Env = append(os.Environ(),
		"GO_W4B_PRISM_HELPER=1",
		"GO_W4B_SLOTS="+strconv.Itoa(slots),
		"GO_W4B_HOLD_CANCEL="+holdFlag,
		"GO_W4B_BUILD_INFO="+buildInfo,
		"LLAMA_SERVER_SLOTS_DEBUG=1",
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
	ls := &w4aLiveServer{
		cmd: cmd, stdin: in, pid: cmd.Process.Pid, port: port,
		url: fmt.Sprintf("http://127.0.0.1:%d", port), startupArgs: args,
	}
	t.Cleanup(ls.stop)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("prism helper ready failed: line=%q err=%v", line, err)
	}
	ticks, err := platforms.ProcessStartTicks(ls.pid)
	if err != nil {
		t.Fatal(err)
	}
	ls.ticks = ticks
	return ls
}

func TestW4bExtensionFreezeReplayAndRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("live extension runner not supported on Windows")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON":     "1",
		"INFERYARD_HOST_LOCK_DIR": filepath.Join(tmp, "locks"),
		"W4B_EXT_API_KEY":         "w4b-ext-secret-123",
	})

	modelPath, tmplPath, bundlePath, _ := w4aWriteLiveAssets(t, tmp)
	srv := w4bStartPrismServer(t, tmp, modelPath, adapters.LlamaCppBuild, 2, true)
	cfgPath, _ := w4aWriteLivePrismConfig(t, tmp, "ext.toml", modelPath, tmplPath, bundlePath, filepath.Join(tmp, "runs"), srv)
	cfgRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfgUpdated := strings.Replace(string(cfgRaw), "[endpoint]\n", "[endpoint]\napi_key_env = \"W4B_EXT_API_KEY\"\n", 1)
	cfgUpdated = strings.Replace(cfgUpdated, fmt.Sprintf("adapter = %q", adapters.PrismAdapterID), fmt.Sprintf("adapter = %q", adapters.LlamaCppAdapterID), 1)
	cfgUpdated = strings.Replace(cfgUpdated, fmt.Sprintf("release = %q", "prism-"+evidence.PrismBuild), fmt.Sprintf("release = %q\nslots_debug = true", adapters.LlamaCppBuild), 1)
	if err := os.WriteFile(cfgPath, []byte(cfgUpdated), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. `extension freeze` writes plan.json with valid hashes.
	specDoc := map[string]any{
		"schema_version": int64(3), "definition": "closed_concurrency.v1",
		"case_ids": []string{"math-01", "math-02"}, "concurrency": int64(2), "server_slots": int64(2),
		"timeout_seconds": 10.0, "drain_timeout_seconds": 2.0, "max_wall_seconds": 30.0,
		"latency_limit_ms": 5000.0, "require_quality": true,
		"max_dispatch_delay_ns": int64(2_000_000_000), "max_client_cpu_fraction": 1.0,
	}
	specRaw, _ := canonicaljson.MarshalCompact(specDoc)
	specPath := filepath.Join(tmp, "ext-spec.json")
	if err := os.WriteFile(specPath, specRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	goFreezeDir := filepath.Join(tmp, "ext-plan-go")
	gfCode, gfOut, gfErr := runCLI(t, root, env, goBin, "extension", "freeze", "--spec", specPath, "--config", cfgPath, "--out", goFreezeDir)
	if gfCode != 0 {
		t.Fatalf("extension freeze failed: code=%d (%s) out=%s", gfCode, gfErr, gfOut)
	}
	freezeDoc := decodeJSONMap(t, "extension freeze", gfOut)
	if freezeDoc["command"] != "extension freeze" || freezeDoc["status"] != "frozen" {
		t.Fatalf("unexpected extension freeze envelope: %s", gfOut)
	}
	if _, err := os.Stat(filepath.Join(goFreezeDir, "plan.json")); err != nil {
		t.Fatalf("expected frozen plan.json: %v", err)
	}

	// 2. `extension replay` on fixture packet -> software_verified + verify passes.
	pktDoc := map[string]any{
		"spec": specDoc, "evidence_kind": "fixture",
		"rows": []map[string]any{
			{"case_id": "math-01", "request_id": "r1", "slot_id": int64(0), "send_ns": int64(10), "end_ns": int64(50), "drain_end_ns": int64(55), "state": "completed", "protocol_complete": true, "quality_pass": true, "idle_confirmed": true, "dispatch_delay_ns": int64(1)},
			{"case_id": "math-02", "request_id": "r2", "slot_id": int64(1), "send_ns": int64(10), "end_ns": int64(60), "drain_end_ns": int64(65), "state": "completed", "protocol_complete": true, "quality_pass": true, "idle_confirmed": true, "dispatch_delay_ns": int64(1)},
		},
	}
	pktRaw, _ := canonicaljson.MarshalCompact(pktDoc)
	pktPath := filepath.Join(tmp, "fixture-pkt.json")
	if err := os.WriteFile(pktPath, pktRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	goReplayRoot := filepath.Join(tmp, "replay-go")
	grCode, grOut, grErr := runCLI(t, root, env, goBin, "extension", "replay", "--packet", pktPath, "--out", goReplayRoot)
	if grCode != 0 {
		t.Fatalf("extension replay failed: code=%d (%s) out=%s", grCode, grErr, grOut)
	}
	var goRepEnv struct {
		Status      string  `json:"status"`
		EvidenceDir *string `json:"evidence_dir"`
	}
	_ = json.Unmarshal(grOut, &goRepEnv)
	if goRepEnv.Status != "software_verified" || goRepEnv.EvidenceDir == nil {
		t.Fatalf("unexpected replay envelope: %s", grOut)
	}
	assertW4aVerify(t, root, goBin, env, *goRepEnv.EvidenceDir, "verified")

	// Reject non-fixture packet in replay (exit 4, offline_import_cannot_grant_live_qualification).
	livePktPath := filepath.Join(tmp, "live-pkt.json")
	pktDoc["evidence_kind"] = "live"
	lpRaw, _ := canonicaljson.MarshalCompact(pktDoc)
	_ = os.WriteFile(livePktPath, lpRaw, 0o600)
	badRepCanon, _ := assertGoCLIExpect(t, root, goBin, env, []string{
		"extension", "replay", "--packet", livePktPath, "--out", filepath.Join(tmp, "bad-replay"),
	}, 4, true)
	if !strings.Contains(badRepCanon, `"offline_import_cannot_grant_live_qualification"`) {
		t.Errorf("expected offline_import_cannot_grant_live_qualification: %s", badRepCanon)
	}

	// 3. `extension run` using built Go CLI binary spawning itself as `_internal extension-guard`, verified via `verify`.
	// Retry only on transient macOS XNU host_statistics coalescing (zero_host_interval) or live ambient >20% CPU spikes.
	var erCode int
	var erOut, erErr []byte
	for attempt := 0; attempt < 5; attempt++ {
		extRunRoot := filepath.Join(tmp, fmt.Sprintf("ext-live-out-%d", attempt))
		erCode, erOut, erErr = runCLI(t, root, env, goBin,
			"extension", "run", "--plan", filepath.Join(goFreezeDir, "plan.json"), "--config", cfgPath, "--out", extRunRoot)
		if erCode == 0 {
			break
		}
		transientHostCPU := false
		var guardianText string
		_ = filepath.WalkDir(extRunRoot, func(p string, d os.DirEntry, e error) error {
			if e == nil && !d.IsDir() && d.Name() == "guardian.jsonl" {
				b, _ := os.ReadFile(p)
				guardianText = string(b)
				if bytes.Contains(b, []byte("zero_host_interval")) ||
					bytes.Contains(b, []byte("host_process_counter_skew")) ||
					bytes.Contains(b, []byte("external_cpu_safety_threshold_reached")) {
					transientHostCPU = true
				}
			}
			return nil
		})
		if !transientHostCPU || attempt == 4 {
			t.Fatalf("extension run failed: code=%d stderr=%s stdout=%s guardian=%s", erCode, erErr, erOut, guardianText)
		}
	}
	var extRunEnv struct {
		Command      string  `json:"command"`
		Status       string  `json:"status"`
		Completeness string  `json:"completeness"`
		EvidenceDir  *string `json:"evidence_dir"`
	}
	if err := json.Unmarshal(erOut, &extRunEnv); err != nil {
		t.Fatalf("invalid extension run JSON: %v\n%s", err, erOut)
	}
	if extRunEnv.Command != "extension run" || extRunEnv.Status != "executed" || extRunEnv.Completeness != "complete" || extRunEnv.EvidenceDir == nil {
		t.Fatalf("unexpected extension run envelope: %s", erOut)
	}
	if _, err := os.Stat(filepath.Join(*extRunEnv.EvidenceDir, "guardian.jsonl")); err != nil {
		t.Fatalf("expected guardian.jsonl written by _internal extension-guard: %v", err)
	}
	assertW4aVerify(t, root, goBin, env, *extRunEnv.EvidenceDir, "verified")
}
