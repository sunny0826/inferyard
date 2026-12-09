package remotenode

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

func TestNativeE2CWorkspaceSetPureGo(t *testing.T) {
	t.Setenv("PATH", "")
	h, _, peer := startNativeAgentForTest(t, "")

	// 1. Switch workspace to a brand-new directory with zero Python available.
	newWS := filepath.Join(t.TempDir(), "ws-pure-go")
	var rootsRes modelRootsResponse
	if err := peer.Call(context.Background(), remote.MethodNodeWorkspaceSet, map[string]any{
		"path": newWS,
	}, &rootsRes); err != nil {
		t.Fatalf("node.workspace.set pure Go: %v", err)
	}
	wantPrimary := filepath.Join(newWS, "models")
	if resolvePathLikePython(rootsRes.PrimaryRoot) != resolvePathLikePython(wantPrimary) {
		t.Fatalf("expected primary_root=%q, got %+v", wantPrimary, rootsRes)
	}
	if resolvePathLikePython(rootsRes.WorkspaceRoot) != resolvePathLikePython(newWS) {
		t.Fatalf("expected workspace_root=%q, got %+v", newWS, rootsRes)
	}
	if !isExistingDir(filepath.Join(newWS, "engines")) || !isExistingDir(filepath.Join(newWS, "models")) {
		t.Fatalf("expected engines/ and models/ created under %q", newWS)
	}
	cfgDoc, err := readExistingJSONMap(filepath.Join(h.stateDir, workspaceConfigFile))
	if err != nil || cfgDoc["path"] != newWS {
		t.Fatalf("unexpected workspace.json: %+v err=%v", cfgDoc, err)
	}
	prev, _ := cfgDoc["previous"].([]any)
	if len(prev) != 1 {
		t.Fatalf("expected 1 previous workspace recorded, got %+v", prev)
	}

	// 2. Reject invalid / relative / symlink workspaces.
	var rpcErr *remote.RPCError
	err = peer.Call(context.Background(), remote.MethodNodeWorkspaceSet, map[string]any{"path": "relative/ws"}, &rootsRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for relative workspace, got %v", err)
	}
	if runtime.GOOS != "windows" {
		symWS := filepath.Join(t.TempDir(), "sym-ws")
		if err := os.Symlink(newWS, symWS); err != nil {
			t.Fatal(err)
		}
		err = peer.Call(context.Background(), remote.MethodNodeWorkspaceSet, map[string]any{"path": symWS}, &rootsRes)
		if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
			t.Fatalf("expected invalid_params for symlink workspace, got %v", err)
		}
	}

	// 3. Active service blocks node.workspace.set with run_active.
	echoProc := startStandaloneEchoProc(t)
	writePythonServiceReceipt(t, h.stateDir, "svc-ws-block", echoProc.pid, echoProc.startTicks, echoProc.port, "running")
	err = peer.Call(context.Background(), remote.MethodNodeWorkspaceSet, map[string]any{
		"path": filepath.Join(t.TempDir(), "ws-blocked"),
	}, &rootsRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "run_active" {
		t.Fatalf("expected run_active when service is running, got %v", err)
	}
}

func TestNativeE2CServiceStartReadySurviveAndStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake llama-server script test")
	}
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	h := startPairedHubHarness(t)

	// Build a minimal executable llama-server shim that answers /health and /v1/models.
	binDir := t.TempDir()
	fakeEngine := filepath.Join(binDir, "llama-server")
	script := fmt.Sprintf(`#!%s
import http.server, json, sys
port = 18080
args = sys.argv[1:]
for i, a in enumerate(args):
    if a == "--port" and i + 1 < len(args):
        port = int(args[i + 1])
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/health":
            self.send_response(200); self.end_headers(); self.wfile.write(b'{"status":"ok"}')
        elif self.path == "/v1/models":
            self.send_response(200); self.end_headers(); self.wfile.write(json.dumps({"data":[{"id":"demo-qwen"}]}).encode())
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

	agent1, err := NewAgent(AgentOptions{
		StateDir:         h.stateDir,
		InitialBackoff:   20 * time.Millisecond,
		PythonExecutable: repoPy,
	})
	if err != nil {
		t.Fatalf("NewAgent 1: %v", err)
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

	// Pre-built plan is rejected over RPC.
	var startRes ServiceRecord
	var rpcErr *remote.RPCError
	err = peer1.Call(context.Background(), remote.MethodServiceStart, map[string]any{
		"plan": map[string]any{"argv": []string{fakeEngine}},
	}, &startRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for pre-built plan, got %v", err)
	}

	// Start real detached service natively in Go.
	if err := peer1.Call(context.Background(), remote.MethodServiceStart, map[string]any{
		"service_id":    "svc-e2c-live",
		"engine_path":   fakeEngine,
		"model_path":    modelFile,
		"ready_timeout": 15,
	}, &startRes); err != nil {
		t.Fatalf("service.start: %v", err)
	}
	t.Cleanup(func() {
		if startRes.PID > 0 {
			_ = proctree.SignalPID(startRes.PID, os.Kill)
		}
	})
	if startRes.ServiceID != "svc-e2c-live" || startRes.PID <= 0 || startRes.StartTicks <= 0 || startRes.Port <= 0 {
		t.Fatalf("unexpected service.start record: %+v", startRes)
	}

	// Wait until Go readiness probe transitions service to running with served_model.
	deadline := time.Now().Add(8 * time.Second)
	var liveRec ServiceRecord
	for time.Now().Before(deadline) {
		var listRes struct {
			Services []ServiceRecord `json:"services"`
		}
		if err := peer1.Call(context.Background(), remote.MethodServiceList, map[string]any{}, &listRes); err == nil {
			for _, s := range listRes.Services {
				if s.ServiceID == "svc-e2c-live" && s.Status == "running" {
					liveRec = s
				}
			}
			if liveRec.Status == "running" {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if liveRec.Status != "running" || liveRec.ServedModel != "demo-qwen" {
		t.Fatalf("expected service running with served_model=demo-qwen, got %+v", liveRec)
	}
	if !agent1.AllowsTunnelPort(liveRec.Port, liveRec.ServiceID) {
		t.Fatalf("expected AllowsTunnelPort=true for Go-started service on port %d", liveRec.Port)
	}

	// Shut down agent1 and confirm the detached service process survives untouched!
	cancel1()
	<-done1
	same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: liveRec.PID, StartTicks: liveRec.StartTicks})
	if err != nil || !same {
		t.Fatalf("expected standalone service PID %d to survive agent exit, same=%v err=%v", liveRec.PID, same, err)
	}

	// Start agent2 on the same stateDir, verify adoption, and stop cleanly via service.stop.
	_, agent2, peer2 := startNativeAgentForTestOnHarness(t, h, repoPy)
	adopted := agent2.AdoptedServices()
	if len(adopted) != 1 || adopted[0].ServiceID != "svc-e2c-live" || adopted[0].PID != liveRec.PID {
		t.Fatalf("expected agent2 to adopt surviving service, got %+v", adopted)
	}
	var stopped ServiceRecord
	if err := peer2.Call(context.Background(), remote.MethodServiceStop, map[string]any{
		"service_id": "svc-e2c-live",
	}, &stopped); err != nil {
		t.Fatalf("service.stop on adopted service: %v", err)
	}
	if stopped.Status != "stopped" {
		t.Fatalf("expected stopped status, got %+v", stopped)
	}
	sameAfter, _ := (proctree.Ops{}).SameProcess(proctree.Identity{PID: liveRec.PID, StartTicks: liveRec.StartTicks})
	if sameAfter {
		t.Fatalf("expected service PID %d exited after service.stop", liveRec.PID)
	}
}

func startNativeAgentForTestOnHarness(t *testing.T, h *pairedHubHarness, pythonExe string) (*pairedHubHarness, *Agent, remote.ControlV2Peer) {
	t.Helper()
	agent, err := NewAgent(AgentOptions{
		StateDir:         h.stateDir,
		InitialBackoff:   20 * time.Millisecond,
		PythonExecutable: pythonExe,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = agent.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	peer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected connected Control v2 peer")
	}
	return h, agent, peer.(remote.ControlV2Peer)
}

func TestNativeE2CJobsPureGoReadsStartCancelAndReportExport(t *testing.T) {
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	h, _, peer := startNativeAgentForTest(t, repoPy)

	// 1. Seed a finished job + context_speed_result.json and verify job.list, job.progress, job.speed_result.
	doneJobDir := filepath.Join(h.stateDir, "jobs", "job-speed-1")
	if err := os.MkdirAll(doneJobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(doneJobDir, "job.json"), []byte(`{"job_id":"job-speed-1","state":"done","status":"done","code":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(doneJobDir, "context_speed_result.json"), []byte(`{"read_state":"readable","samples":[{"context":4096}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var listRes struct {
		Jobs []map[string]any `json:"jobs"`
	}
	if err := peer.Call(context.Background(), remote.MethodJobList, map[string]any{}, &listRes); err != nil {
		t.Fatalf("job.list: %v", err)
	}
	if len(listRes.Jobs) != 1 || listRes.Jobs[0]["job_id"] != "job-speed-1" {
		t.Fatalf("unexpected job.list: %+v", listRes.Jobs)
	}

	var progRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodJobProgress, map[string]any{"job_id": "job-speed-1"}, &progRes); err != nil {
		t.Fatalf("job.progress: %v", err)
	}
	if progRes["cancel_requested"] != false {
		t.Fatalf("expected cancel_requested=false, got %+v", progRes)
	}

	var speedRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodJobSpeedResult, map[string]any{"job_id": "job-speed-1"}, &speedRes); err != nil {
		t.Fatalf("job.speed_result: %v", err)
	}
	if speedRes["read_state"] != "readable" {
		t.Fatalf("unexpected job.speed_result: %+v", speedRes)
	}

	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodJobProgress, map[string]any{"job_id": "missing-job"}, &progRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for missing job_id, got %v", err)
	}

	// 2. Synchronous validation error on invalid job.start leaves no orphan job dir.
	var jobStartRes map[string]any
	err = peer.Call(context.Background(), remote.MethodJobStart, map[string]any{
		"job_id":  "job-invalid-1",
		"action":  "context_speed",
		"model":   "/tmp/m.gguf",
		"engine":  "/tmp/e",
		"context": 999999,
	}, &jobStartRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for unsupported context_speed size, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(h.stateDir, "jobs", "job-invalid-1")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected invalid job dir not created, err=%v", statErr)
	}

	// 3. Valid report.export via report_id overlays provenance.json and rejects invalid report_id.
	repDir := filepath.Join(h.stateDir, "reports", "rep-e2c")
	runDir := filepath.Join(t.TempDir(), "raw-run-1")
	if err := os.MkdirAll(repDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	studioJSON := fmt.Sprintf(`{"schema_version":3,"kind":"studio-report.v1","runs":[{"source":{"run_id":"run-e2c","path":%q},"model":"m","threads":null,"diagnostic":false,"facets":{"bundle_label":"zh-core-v2 · 2.0.0-draft.1"},"profile":{"title":"m","engine":{"binary_path":null,"adapter":"local_openai_v1","backend":"metal"},"machine":{"cpu":"Apple M5 Pro","logical_cpus":15,"memory_total_bytes":68719476736}},"summary":{"completion_rate":{"numerator":1,"denominator":1,"excluded":0},"stop_reason":"completed"},"dashboard":{"quality":{"numerator":1,"denominator":1,"excluded":0,"complete":true,"reason":null},"categories":[{"id":"qa","label":"QA","rate":{"numerator":1,"denominator":1,"excluded":0}}],"latency":{"sample_count":1,"excluded":0,"min":190,"p50":190,"p95":null,"max":190},"sampled_peak_rss_bytes":5575409664,"sampled_peak_rss_reason":null,"sampled_minimum_available_bytes":42949672960,"minimum_available_reason":null,"throughput":{"requests_per_second":3.1,"requests_per_second_reason":null,"output_tokens_per_second":29.95,"output_tokens_per_second_reason":null,"goodput_per_second":null,"goodput_per_second_reason":"thresholds_not_preregistered"}},"requests":[{"case_id":"c1","category_label":"QA","state":"completed","quality":"pass","latency_ms":190}]}]}`, runDir)
	if err := os.WriteFile(filepath.Join(repDir, "studio.json"), []byte(studioJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repDir, "provenance.json"), []byte(`{"verified_from_raw":true,"exclusivity":"exclusive"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var exportRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodReportExport, map[string]any{
		"report_id": "rep-e2c",
	}, &exportRes); err != nil {
		t.Fatalf("report.export: %v", err)
	}
	if exportRes["verified_from_raw"] != true || exportRes["exclusivity"] != "exclusive" {
		t.Fatalf("expected provenance overlay on report.export, got %+v", exportRes)
	}
	err = peer.Call(context.Background(), remote.MethodReportExport, map[string]any{
		"report_id": "../escape",
	}, &exportRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for invalid report_id, got %v", err)
	}

	// 4. Slow loopback endpoint + real job.start + cooperative job.cancel drains worker cleanly.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()
	cfgPath := filepath.Clean(filepath.Join("..", "..", "..", "cli", "tests", "fixtures", "config", "valid.toml"))
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("repo valid.toml fixture missing at %q: %v", cfgPath, err)
	}
	if err := peer.Call(context.Background(), remote.MethodJobStart, map[string]any{
		"job_id":       "job-cancel-e2c",
		"config_path":  cfgPath,
		"endpoint_url": slowSrv.URL,
	}, &jobStartRes); err != nil {
		t.Fatalf("job.start: %v", err)
	}
	var cancelRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodJobCancel, map[string]any{
		"job_id":                "job-cancel-e2c",
		"force":                 true,
		"drain_timeout_seconds": 1,
	}, &cancelRes); err != nil {
		t.Fatalf("job.cancel: %v", err)
	}
	if cancelRes["state"] != "cancelled" || cancelRes["cancel_requested"] != true {
		t.Fatalf("expected cancelled job record, got %+v", cancelRes)
	}
	if !isPlainRegularFile(filepath.Join(h.stateDir, "jobs", "job-cancel-e2c", "cancel.json")) {
		t.Fatal("expected cancel.json marker persisted on disk")
	}
}

func writeMinimalGGUF(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(3))
	writeKVStr := func(k, v string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(v)))
		buf.WriteString(v)
	}
	writeKVU32 := func(k string, v uint32) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	writeKVStr("general.architecture", "qwen3")
	writeKVU32("qwen3.context_length", 32768)
	writeKVStr("tokenizer.chat_template", "{{ messages }}")
	buf.WriteString("tensors")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
