package e2e

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

var loopbackAgentPortCounter atomic.Int32

func nextLoopbackAgentPortStart() int {
	slot := int(loopbackAgentPortCounter.Add(1)-1) % 90
	return 52100 + slot*100
}

func pairLoopbackNode(t *testing.T, env *Env, svc *core.Service, hub remote.Hub, cliPath, stateDir string) string {
	t.Helper()
	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	if apiErr != nil {
		t.Fatalf("StartNodePairing: %+v", apiErr)
	}
	udpProvider := hub.(interface{ UDPAddr() string })
	_, udpPort, err := net.SplitHostPort(udpProvider.UDPAddr())
	if err != nil {
		t.Fatal(err)
	}
	joinDone := make(chan error, 1)
	var joinOut []byte
	go func() {
		cmd := env.Command(cliPath, "join", session.FormattedCode, "--discover-port", udpPort, "--state-dir", stateDir, "--no-autostart")
		joinOut, err = cmd.CombinedOutput()
		joinDone <- err
	}()
	var pairReq remote.PairingRequest
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if pending := svc.PendingPairingRequests(); len(pending) > 0 {
			pairReq = pending[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pairReq.RequestID == "" {
		t.Fatalf("pairing request timeout; join out=%s", string(joinOut))
	}
	creds, apiErr := svc.DecideNodePairing(remote.PairingDecision{
		RequestID: pairReq.RequestID, Option: remote.PairingApprove, DisplayName: "Unified-UX-Node",
	})
	if apiErr != nil {
		t.Fatalf("DecideNodePairing: %+v", apiErr)
	}
	if joinErr := <-joinDone; joinErr != nil {
		t.Fatalf("inferyard join: %v\n%s", joinErr, string(joinOut))
	}
	return creds.NodeID
}

func startLoopbackNodeAgent(t *testing.T, cliPath, stateDir, hubAddr, agentHostDir string) (*exec.Cmd, context.CancelFunc, *syncBuffer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, cliPath, "agent", "run", "--state-dir", stateDir, "--hub", hubAddr)
	cmd.Env = withEnvOverride(os.Environ(), "PYTHONPATH", agentHostDir)
	cmd.Env = withEnvOverride(cmd.Env, "INFERYARD_E2E_NODE_FAKE", "1")
	cmd.Env = withEnvOverride(cmd.Env, "INFERYARD_E2E_PORT_START", strconv.Itoa(nextLoopbackAgentPortStart()))
	out := &syncBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start agent run: %v", err)
	}
	return cmd, cancel, out
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitNodeOnline(t *testing.T, svc *core.Service, nodeID string, agentOut *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if snap, err := svc.Node(nodeID); err == nil && snap.Online {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("node %s did not come online;\n%s", nodeID, agentOut.String())
}

func waitNodeOffline(t *testing.T, svc *core.Service, nodeID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if snap, err := svc.Node(nodeID); err == nil && !snap.Online {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("node %s did not transition offline", nodeID)
}

func waitRemoteDownloadDone(t *testing.T, svc *core.Service, nodeID, taskID string, agentOut *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := svc.Node(nodeID)
		if err == nil {
			for _, dl := range snap.Downloads {
				if dl.TaskID == taskID {
					if dl.State == "done" {
						return
					}
					if dl.State == "failed" || dl.State == "cancelled" {
						t.Fatalf("download %s ended in %s: %+v\nagent:\n%s", taskID, dl.State, dl.Error, agentOut.String())
					}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("download %s timed out\nagent:\n%s", taskID, agentOut.String())
}

func waitRemoteServiceRunning(t *testing.T, svc *core.Service, nodeID, serviceID string, agentOut *syncBuffer) core.EngineState {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := svc.Node(nodeID)
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		for _, st := range snap.Services {
			if st.ServiceID == serviceID || serviceID == "" {
				if st.State == "running" {
					return st
				}
				if st.State == "failed" {
					t.Fatalf("remote service %s failed: %+v\nagent:\n%s", serviceID, st.Error, agentOut.String())
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("remote service %s did not reach running\nagent:\n%s", serviceID, agentOut.String())
	return core.EngineState{}
}

func waitRemoteJobDone(t *testing.T, svc *core.Service, nodeID, jobID string, agentOut *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := svc.Node(nodeID)
		if err == nil {
			for _, job := range snap.Jobs {
				if job.Task.TaskId == jobID {
					switch job.Task.State {
					case "done":
						return
					case "failed", "cancelled":
						t.Fatalf("remote job %s ended in %s: err=%+v exit=%+v\nagent:\n%s", jobID, job.Task.State, job.Task.Error, job.Task.Exit, agentOut.String())
					}
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("remote job %s timed out\nagent:\n%s", jobID, agentOut.String())
}

func waitAutoSyncedRemoteReport(t *testing.T, svc *core.Service, nodeID string, agentOut *syncBuffer) core.UnifiedReportSummary {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		reports, err := svc.AllReports()
		if err == nil {
			for _, rep := range reports {
				if rep.IsRemote && rep.NodeID == nodeID {
					return rep
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("remote report for node %s was not auto-synced\nagent:\n%s", nodeID, agentOut.String())
	return core.UnifiedReportSummary{}
}

func fakeGGUFWithCtx(ctxLen uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	kvs := []struct {
		key  string
		kind uint32
		str  string
		num  uint32
	}{
		{"general.name", 8, DisplayName, 0},
		{"general.architecture", 8, "llama", 0},
		{"general.file_type", 4, "", 0},
		{"llama.context_length", 4, "", ctxLen},
		{"tokenizer.chat_template", 8, "{{ messages }}", 0},
	}
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kvs)))
	for _, kv := range kvs {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kv.key)))
		buf.WriteString(kv.key)
		_ = binary.Write(&buf, binary.LittleEndian, kv.kind)
		if kv.kind == 8 {
			_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kv.str)))
			buf.WriteString(kv.str)
		} else {
			_ = binary.Write(&buf, binary.LittleEndian, kv.num)
		}
	}
	return buf.Bytes()
}

func serveNodeFakeEngine(args []string) {
	if slices.Contains(args, "--version") {
		fmt.Println("prism-b10743-adfffbe")
		os.Exit(0)
	}
	host, port, modelPath, alias, tmplFile := "127.0.0.1", "8080", "", "", ""
	var nCtx int64 = 4096
	for i := 0; i < len(args); i++ {
		if i+1 >= len(args) {
			break
		}
		switch args[i] {
		case "--host":
			host, i = args[i+1], i+1
		case "--port":
			port, i = args[i+1], i+1
		case "-m", "--model":
			modelPath, i = args[i+1], i+1
		case "--alias", "--served-model-name":
			alias, i = args[i+1], i+1
		case "-c", "--ctx-size", "--context-length", "--max-model-len":
			nCtx, _ = strconv.ParseInt(args[i+1], 10, 64)
			i++
		case "--chat-template-file":
			tmplFile, i = args[i+1], i+1
		}
	}
	if alias == "" && modelPath != "" {
		alias = strings.TrimSuffix(filepath.Base(modelPath), filepath.Ext(modelPath))
	}
	chatTemplate := "{{ messages }}"
	if tmplFile != "" {
		if raw, err := os.ReadFile(tmplFile); err == nil {
			chatTemplate = string(raw)
		}
	}

	var mu sync.Mutex
	params := DefaultGeneration()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = fmt.Fprint(w, "llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n")
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"data": []map[string]any{{"id": alias, "object": "model"}}})
	})
	mux.HandleFunc("/props", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"build_info":                  fakeBuildInfo,
			"total_slots":                 1,
			"default_generation_settings": map[string]any{"n_ctx": nCtx},
			"model_path":                  modelPath,
			"chat_template":               chatTemplate,
		})
	})
	mux.HandleFunc("/slots", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		cp := make(map[string]any, len(params))
		for k, v := range params {
			cp[k] = v
		}
		mu.Unlock()
		writeJSON(w, []map[string]any{{"id": 0, "is_processing": false, "n_ctx": nCtx, "params": cp}})
	})
	mux.HandleFunc("/apply-template", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		readJSON(r, &body)
		rendered := renderMessages(body["messages"])
		if len(rendered) > 1000 {
			rendered = "formal-rendered"
		}
		writeJSON(w, map[string]any{"prompt": rendered})
	})
	mux.HandleFunc("/tokenize", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		readJSON(r, &body)
		content, _ := body["content"].(string)
		n := max(1, tokenCount(content))
		if content == "formal-rendered" {
			n = 100
		}
		toks := make([]int, n)
		for i := range toks {
			toks[i] = i
		}
		writeJSON(w, map[string]any{"tokens": toks})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		readJSON(r, &body)
		mu.Lock()
		for k, v := range body {
			params[k] = v
		}
		mu.Unlock()

		rendered := renderMessages(body["messages"])
		formal := len(rendered) > 1000
		maxTok, _ := body["max_tokens"].(float64)
		isSpeed := int(maxTok) == 256
		promptN := max(1, tokenCount(rendered))
		if formal {
			promptN = 100
		}
		outText := "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 100 100\"><circle cx=\"50\" cy=\"50\" r=\"40\"/></svg>"
		compN, finishReason := tokenCount(outText), "stop"
		if isSpeed {
			outText, compN, finishReason = "fixture", 256, "length"
		}
		usage := map[string]any{"prompt_tokens": promptN, "completion_tokens": compN}
		timings := map[string]any{"cache_n": 0, "prompt_n": promptN, "prompt_ms": 400.0, "predicted_n": compN, "predicted_ms": 500.0}
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			writeSSE(w, flusher, map[string]any{
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": outText}, "finish_reason": finishReason}},
				"usage":   usage,
				"timings": timings,
			})
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		writeJSON(w, map[string]any{
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": outText}, "finish_reason": finishReason}},
			"usage":   usage,
			"timings": timings,
		})
	})
	if err := http.ListenAndServe(host+":"+port, mux); err != nil {
		os.Exit(1)
	}
}
