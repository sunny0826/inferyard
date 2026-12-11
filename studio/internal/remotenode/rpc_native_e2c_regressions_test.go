package remotenode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	rt "inferyard/internal/runtime"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

func TestNativeE2CRound1LogTailRedaction(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX crashing service script test")
	}
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	h, _, peer := startNativeAgentForTest(t, repoPy)
	binDir := t.TempDir()
	fakeEngine := filepath.Join(binDir, "llama-server")
	script := fmt.Sprintf(`#!%s
import sys, time
for idx in range(1, 13):
    sys.stderr.write(f"boot line {idx}\n")
sys.stderr.write("proxy=https://admin:topsecret123@proxy.corp:8080\n")
sys.stderr.write("\x1b[31mauth Header Bearer sk-secretkey123456 --api-key=mysecretval\x1b[0m\n")
sys.stderr.write("fatal exit\n")
sys.stderr.flush()
time.sleep(0.15)
sys.exit(2)
`, repoPy)
	if err := os.WriteFile(fakeEngine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(t.TempDir(), "demo.gguf")
	writeMinimalGGUF(t, modelFile)

	var startRes ServiceRecord
	if err := peer.Call(context.Background(), remote.MethodServiceStart, map[string]any{
		"service_id":    "svc-secret-crash",
		"engine_path":   fakeEngine,
		"model_path":    modelFile,
		"ready_timeout": 5,
	}, &startRes); err != nil {
		t.Fatalf("service.start: %v", err)
	}
	ev := waitPeerEventName(t, h.events, remote.EventServiceExited)
	var emitted ServiceRecord
	if err := json.Unmarshal(ev.Payload, &emitted); err != nil {
		t.Fatalf("unmarshal service.exited: %v", err)
	}
	rawDisk, err := os.ReadFile(filepath.Join(h.stateDir, "services", "svc-secret-crash", "receipt.json"))
	if err != nil {
		t.Fatalf("read receipt.json: %v", err)
	}
	var persisted ServiceRecord
	if err := json.Unmarshal(rawDisk, &persisted); err != nil {
		t.Fatalf("unmarshal receipt.json: %v", err)
	}
	for label, tail := range map[string][]string{"emitted": emitted.LogTail, "persisted": persisted.LogTail} {
		if len(tail) != 8 {
			t.Fatalf("%s log_tail len=%d, want 8 (%v)", label, len(tail), tail)
		}
		joined := strings.Join(tail, "\n")
		for _, secret := range []string{"topsecret123", "sk-secretkey123456", "mysecretval", "\x1b"} {
			if strings.Contains(joined, secret) {
				t.Fatalf("%s log_tail leaked %q: %s", label, secret, joined)
			}
		}
		if !strings.Contains(joined, "https://***@proxy.corp:8080") || !strings.Contains(joined, "Bearer ***") || !strings.Contains(joined, "--api-key=***") {
			t.Fatalf("%s log_tail missing expected redactions: %s", label, joined)
		}
	}
}

func TestNativeE2CRound1StartupTimeoutKillsChildProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process tree test")
	}
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	h, _, peer := startNativeAgentForTest(t, repoPy)
	childMeta := filepath.Join(t.TempDir(), "child.json")
	fakeEngine := filepath.Join(t.TempDir(), "llama-server")
	script := fmt.Sprintf(`#!%s
import json, subprocess, sys, time
from inferyard.platforms.identity import process_start_ticks
child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
with open(%q, "w", encoding="utf-8") as fh:
    json.dump({"pid": child.pid, "ticks": process_start_ticks(child.pid)}, fh)
time.sleep(60)
`, repoPy, childMeta)
	if err := os.WriteFile(fakeEngine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(t.TempDir(), "demo.gguf")
	writeMinimalGGUF(t, modelFile)

	var startRes ServiceRecord
	if err := peer.Call(context.Background(), remote.MethodServiceStart, map[string]any{
		"service_id":    "svc-timeout-tree",
		"engine_path":   fakeEngine,
		"model_path":    modelFile,
		"ready_timeout": 0.6,
	}, &startRes); err != nil {
		t.Fatalf("service.start: %v", err)
	}
	// Wait until child metadata is written, then wait for startup_timeout event.
	waitPeerEventName(t, h.events, remote.EventServiceExited)
	raw, err := os.ReadFile(childMeta)
	if err != nil {
		t.Fatalf("expected child metadata written: %v", err)
	}
	var child struct {
		PID   int64 `json:"pid"`
		Ticks int64 `json:"ticks"`
	}
	if err := json.Unmarshal(raw, &child); err != nil || child.PID <= 0 {
		t.Fatalf("invalid child metadata: %s err=%v", string(raw), err)
	}
	t.Cleanup(func() { _ = proctree.SignalPID(child.PID, os.Kill) })
	same, _ := (proctree.Ops{}).SameProcess(proctree.Identity{PID: child.PID, StartTicks: child.Ticks})
	if same {
		t.Fatalf("expected child PID %d terminated on startup_timeout", child.PID)
	}
}

func TestNativeE2CRound1RunningSamplesMemoryAndLateServedModel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake llama-server script test")
	}
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	_, _, peer := startNativeAgentForTest(t, repoPy)
	fakeEngine := filepath.Join(t.TempDir(), "llama-server")
	script := fmt.Sprintf(`#!%s
import http.server, json, sys, time
port = 18080
args = sys.argv[1:]
for i, a in enumerate(args):
    if a == "--port" and i + 1 < len(args):
        port = int(args[i + 1])
started = time.monotonic()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/health":
            self.send_response(200); self.end_headers(); self.wfile.write(b'{"status":"ok"}')
        elif self.path == "/v1/models":
            if time.monotonic() - started < 1.0:
                self.send_response(503); self.end_headers()
            else:
                self.send_response(200); self.end_headers(); self.wfile.write(json.dumps({"data":[{"id":"late-model"}]}).encode())
        else:
            self.send_response(404); self.end_headers()
    def log_message(self, *a): pass
http.server.ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
`, repoPy)
	if err := os.WriteFile(fakeEngine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(t.TempDir(), "demo.gguf")
	writeMinimalGGUF(t, modelFile)

	var startRes ServiceRecord
	if err := peer.Call(context.Background(), remote.MethodServiceStart, map[string]any{
		"service_id":    "svc-late-model",
		"engine_path":   fakeEngine,
		"model_path":    modelFile,
		"ready_timeout": 10,
	}, &startRes); err != nil {
		t.Fatalf("service.start: %v", err)
	}
	t.Cleanup(func() {
		var stopped ServiceRecord
		_ = peer.Call(context.Background(), remote.MethodServiceStop, map[string]any{"service_id": "svc-late-model"}, &stopped)
		if startRes.PID > 0 {
			_ = proctree.SignalPID(startRes.PID, os.Kill)
		}
	})

	deadline := time.Now().Add(8 * time.Second)
	var latest ServiceRecord
	for time.Now().Before(deadline) {
		var listRes struct {
			Services []ServiceRecord `json:"services"`
		}
		if err := peer.Call(context.Background(), remote.MethodServiceList, map[string]any{}, &listRes); err == nil {
			for _, s := range listRes.Services {
				if s.ServiceID == "svc-late-model" {
					latest = s
				}
			}
			if latest.Status == "running" && latest.ServedModel == "late-model" && latest.MemoryBytes != nil && *latest.MemoryBytes > 0 {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if latest.Status != "running" || latest.ServedModel != "late-model" || latest.MemoryBytes == nil || *latest.MemoryBytes <= 0 {
		t.Fatalf("expected running + memory_bytes>0 + served_model=late-model, got %+v", latest)
	}
}

func TestNativeE2CRound1QueuedConfigFrozenAndGracefulCloseCancelsQueue(t *testing.T) {
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	h := startPairedHubHarness(t)
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(15 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	// Copy valid.toml to a mutable temp directory along with its referenced bundle fixture.
	srcCfg := filepath.Clean(filepath.Join("..", "..", "..", "cli", "tests", "fixtures", "config", "valid.toml"))
	srcBundle, err := filepath.Abs(filepath.Join("..", "..", "..", "cli", "tests", "fixtures", "contracts", "bundle.valid.json"))
	if err != nil {
		t.Fatalf("abs bundle: %v", err)
	}
	cfgBytes, err := os.ReadFile(srcCfg)
	if err != nil {
		t.Fatalf("read valid.toml: %v", err)
	}
	tmpCfgDir := t.TempDir()
	tmpCfg := filepath.Join(tmpCfgDir, "bench.toml")
	mutated := strings.ReplaceAll(string(cfgBytes), `../contracts/bundle.valid.json`, filepath.ToSlash(srcBundle))
	if err := os.WriteFile(tmpCfg, []byte(mutated), 0o600); err != nil {
		t.Fatal(err)
	}

	agent1, err := NewAgent(AgentOptions{
		StateDir:       h.stateDir,
		InitialBackoff: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewAgent 1: %v", err)
	}
	agent1.jobs.execStandardFn = func(ctx context.Context, _ preparedCommandRequest) rt.RunResult {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, slowSrv.URL, nil)
		client := &http.Client{Transport: loopbackProbeTransport}
		resp, reqErr := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if ctx.Err() != nil || reqErr != nil {
			return rt.RunResult{ExitCode: 130, Status: "interrupted", Completeness: "incomplete"}
		}
		return rt.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete"}
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		_ = agent1.Run(ctx1)
	}()
	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	rawPeer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected connected peer 1")
	}
	peer1 := rawPeer.(remote.ControlV2Peer)

	// Start job-1 (occupies FIFO) and job-2 (queued with seed = 42).
	var j1, j2 map[string]any
	if err := peer1.Call(context.Background(), remote.MethodJobStart, map[string]any{
		"job_id": "job-q-1", "config_path": tmpCfg, "endpoint_url": slowSrv.URL,
	}, &j1); err != nil {
		t.Fatalf("job.start 1: %v", err)
	}
	if err := peer1.Call(context.Background(), remote.MethodJobStart, map[string]any{
		"job_id": "job-q-2", "config_path": tmpCfg, "endpoint_url": slowSrv.URL,
	}, &j2); err != nil {
		t.Fatalf("job.start 2: %v", err)
	}

	// Mutate bench.toml after submission -> job-q-2's frozen snapshot must retain seed=42!
	if err := os.WriteFile(tmpCfg, []byte(strings.ReplaceAll(mutated, "seed = 42", "seed = 84")), 0o600); err != nil {
		t.Fatal(err)
	}
	snapDoc, err := readExistingJSONMap(filepath.Join(h.stateDir, "jobs", "job-q-2", "_prepared_request.json"))
	if err != nil || snapDoc == nil {
		t.Fatalf("expected _prepared_request.json snapshot, err=%v", err)
	}
	loaded, _ := snapDoc["loaded"].(map[string]any)
	cfgMap, _ := loaded["config"].(map[string]any)
	genMap, _ := cfgMap["generation"].(map[string]any)
	if fmt.Sprint(genMap["seed"]) != "42" {
		t.Fatalf("expected frozen queued seed=42 despite post-submit edit to 84, got %v", genMap["seed"])
	}

	// Gracefully shut down agent1 -> queued job-q-2 must become cancelled / code=130 on disk and stay cancelled after reconnect!
	cancel1()
	<-done1
	docAfterClose, err := readExistingJSONMap(filepath.Join(h.stateDir, "jobs", "job-q-2", "job.json"))
	if err != nil || docAfterClose["state"] != "cancelled" || fmt.Sprint(docAfterClose["code"]) != "130" {
		t.Fatalf("expected queued job cancelled/130 after graceful close, got %+v err=%v", docAfterClose, err)
	}

	_, _, peer2 := startNativeAgentForTestOnHarness(t, h, repoPy)
	var prog map[string]any
	if err := peer2.Call(context.Background(), remote.MethodJobProgress, map[string]any{"job_id": "job-q-2"}, &prog); err != nil {
		t.Fatalf("job.progress after reconnect: %v", err)
	}
	if prog["state"] != "cancelled" || fmt.Sprint(prog["code"]) != "130" {
		t.Fatalf("expected queued job to remain cancelled/130 after reconnect, got %+v", prog)
	}

	// Non-blocking adopted ready_timeout elapsed subtraction check.
	past := time.Now().UTC().Add(-4200 * time.Millisecond).Format(time.RFC3339Nano)
	rem := remainingAdoptedReadyTimeout(ServiceRecord{ReadyTimeout: 4, StartedAt: past})
	if rem != 50*time.Millisecond {
		t.Fatalf("expected 50ms remaining timeout after 4.2s elapsed on 4s ready_timeout, got %v", rem)
	}
}
