package e2e

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

var (
	loopbackAgentPortCounter atomic.Int32
	sharedInferyarddOnce     sync.Once
	sharedInferyarddDir      string
	sharedInferyarddPath     string
	sharedInferyarddErr      error
)

func inferyarddBinName() string {
	if runtime.GOOS == "windows" {
		return "inferyardd.exe"
	}
	return "inferyardd"
}

func sharedInferyarddBinary(t *testing.T) string {
	t.Helper()
	sharedInferyarddOnce.Do(func() {
		dir, err := os.MkdirTemp("", "inferyard-e2e-bin-*")
		if err != nil {
			sharedInferyarddErr = fmt.Errorf("mkdir temp inferyardd dir: %w", err)
			return
		}
		sharedInferyarddDir = dir
		binPath := filepath.Join(dir, inferyarddBinName())
		cmd := exec.Command("go", "build", "-o", binPath, "./cmd/inferyardd")
		cmd.Dir = filepath.Join(repoRoot(t), "studio")
		if out, err := cmd.CombinedOutput(); err != nil {
			sharedInferyarddErr = fmt.Errorf("go build inferyardd: %v\n%s", err, string(out))
			return
		}
		sharedInferyarddPath = binPath
	})
	if sharedInferyarddErr != nil {
		t.Fatal(sharedInferyarddErr)
	}
	return sharedInferyarddPath
}

func cleanupSharedInferyarddBinary() {
	if sharedInferyarddDir != "" {
		_ = os.RemoveAll(sharedInferyarddDir)
	}
}

func findDirectWorkspacePython(t *testing.T, cliPath string) string {
	t.Helper()
	project := filepath.Join(repoRoot(t), "cli")
	candidates := []string{
		filepath.Join(project, ".venv", "bin", "python"),
		filepath.Join(project, ".venv", "Scripts", "python.exe"),
	}
	if cliDir := filepath.Dir(cliPath); cliDir != "" {
		for _, name := range []string{"python", "python3", "python.exe"} {
			candidates = append(candidates, filepath.Join(cliDir, name))
		}
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func nextLoopbackAgentPortStart() int {
	slot := int(loopbackAgentPortCounter.Add(1)-1) % 90
	return 52100 + slot*100
}

type loopbackRemoteEnv struct {
	env         *Env
	svc         *core.Service
	hub         remote.Hub
	stateDir    string
	agentDir    string
	nodeID      string
	agentOut    *syncBuffer
	stopAgent   func()
	agentStopped bool
}

func setupLoopbackHub(t *testing.T, cliVersion string, extra ...func(*remote.HubConfig)) (*Env, *core.Service, remote.Hub, string, string) {
	t.Helper()
	cliPath := ResolveCLI(t)
	env := NewEnv(t, cliPath)
	root := evalPath(t.TempDir())
	hubDir, stateDir, agentHostDir := filepath.Join(root, "hub"), filepath.Join(root, "agent-state"), filepath.Join(root, "agent-host")
	if err := os.MkdirAll(agentHostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentHostDir, "sitecustomize.py"), cliBootstrap, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := remote.HubConfig{
		DataDir:        hubDir,
		ListenAddr:     "127.0.0.1:0",
		UDPJoinAddr:    "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1"},
		CLIVersion:     cliVersion,
	}
	for _, fn := range extra {
		fn(&cfg)
	}
	hub, err := remote.NewHub(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	env.Options.RemoteHub = hub
	svc := newTestService(t, env, 15*time.Second, false)
	return env, svc, hub, stateDir, agentHostDir
}

func startPairedLoopbackNode(t *testing.T, displayName string) *loopbackRemoteEnv {
	t.Helper()
	env, svc, hub, stateDir, agentHostDir := setupLoopbackHub(t, core.Version)
	updateSettings(t, svc, map[string]any{"inferyard_path": env.CLIPath, "workspace_root": env.Workspace})
	nodeID := pairLoopbackNode(t, env, svc, hub, env.CLIPath, stateDir, displayName)
	agentCmd, cancelAgent, agentOut := startLoopbackNodeAgent(t, env.CLIPath, stateDir, hub.Addr(), agentHostDir)
	re := &loopbackRemoteEnv{
		env: env, svc: svc, hub: hub, stateDir: stateDir, agentDir: agentHostDir,
		nodeID: nodeID, agentOut: agentOut,
	}
	re.stopAgent = func() {
		if !re.agentStopped {
			re.agentStopped = true
			cancelAgent()
			_ = agentCmd.Wait()
		}
	}
	t.Cleanup(re.stopAgent)
	waitNodeOnline(t, svc, nodeID, agentOut)
	return re
}

func stageRemoteFakeModel(t *testing.T, stateDir, filename, displayName string, ctxLen uint32) string {
	t.Helper()
	modelPath := filepath.Join(stateDir, "workspace", "models", filename)
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, fakeGGUFNamed(displayName, ctxLen), 0o600); err != nil {
		t.Fatal(err)
	}
	return modelPath
}

func stageRemoteFakeEngine(t *testing.T, stateDir, dirName, release, sourceURL string) (string, string) {
	t.Helper()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(stateDir, "workspace", "engines", dirName)
	exe := filepath.Join(dir, llamaServerBinaryName())
	copyExecutableFile(t, testBin, exe)
	writeJSONFile(t, filepath.Join(dir, "engine-prepare.json"), map[string]any{
		"family": "llama-cpp", "engine_release": release, "engine": exe, "source_url": sourceURL,
	})
	return dir, exe
}

func runJoinAndApprove(
	t *testing.T,
	env *Env,
	cliPath string,
	joinArgs []string,
	pendingFn func() []remote.PairingRequest,
	approveFn func(requestID string) (string, error),
) string {
	t.Helper()
	joinDone := make(chan error, 1)
	var joinOut []byte
	go func() {
		var runErr error
		joinOut, runErr = env.Command(cliPath, joinArgs...).CombinedOutput()
		joinDone <- runErr
	}()
	var pairReq remote.PairingRequest
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if pending := pendingFn(); len(pending) > 0 {
			pairReq = pending[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pairReq.RequestID == "" {
		t.Fatalf("pairing request timeout; join out=%s", string(joinOut))
	}
	nodeID, err := approveFn(pairReq.RequestID)
	if err != nil {
		t.Fatalf("approve pairing: %v", err)
	}
	if joinErr := <-joinDone; joinErr != nil {
		t.Fatalf("inferyard join %v failed: %v\n%s", joinArgs, joinErr, string(joinOut))
	}
	return nodeID
}

func pairLoopbackNode(t *testing.T, env *Env, svc *core.Service, hub remote.Hub, cliPath, stateDir, displayName string) string {
	t.Helper()
	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	if apiErr != nil {
		t.Fatalf("StartNodePairing: %+v", apiErr)
	}
	_, udpPort, err := net.SplitHostPort(hub.(interface{ UDPAddr() string }).UDPAddr())
	if err != nil {
		t.Fatal(err)
	}
	return runJoinAndApprove(
		t, env, cliPath,
		[]string{"join", session.FormattedCode, "--discover-port", udpPort, "--state-dir", stateDir, "--no-autostart"},
		svc.PendingPairingRequests,
		func(reqID string) (string, error) {
			creds, decErr := svc.DecideNodePairing(remote.PairingDecision{
				RequestID: reqID, Option: remote.PairingApprove, DisplayName: displayName,
			})
			if decErr != nil {
				return "", fmt.Errorf("%+v", decErr)
			}
			return creds.NodeID, nil
		},
	)
}

func startLoopbackNodeAgent(t *testing.T, cliPath, stateDir, hubAddr, agentHostDir string) (*exec.Cmd, context.CancelFunc, *syncBuffer) {
	t.Helper()
	inferyarddBin := sharedInferyarddBinary(t)
	portStart := strconv.Itoa(nextLoopbackAgentPortStart())
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, cliPath, "agent", "run", "--state-dir", stateDir, "--hub", hubAddr)
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error {
			return cmd.Process.Signal(syscall.SIGTERM)
		}
		cmd.WaitDelay = 3 * time.Second
	}
	cmd.Env = withEnvOverride(os.Environ(), "PYTHONPATH", agentHostDir)
	cmd.Env = withEnvOverride(cmd.Env, "INFERYARDD_BIN", inferyarddBin)
	if pyExe := findDirectWorkspacePython(t, cliPath); pyExe != "" {
		cmd.Env = withEnvOverride(cmd.Env, "INFERYARD_PYTHON", pyExe)
	}
	cmd.Env = withEnvOverride(cmd.Env, "INFERYARD_E2E_NODE_FAKE", "1")
	cmd.Env = withEnvOverride(cmd.Env, "INFERYARD_E2E_PORT_START", portStart)
	cmd.Env = withEnvOverride(cmd.Env, "INFERYARD_SERVICE_PORT_START", portStart)
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start agent run: %v", err)
	}
	return cmd, cancel, out
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.Write(p) }
func (b *syncBuffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.String() }

func waitNodeOnline(t *testing.T, svc *core.Service, nodeID string, agentOut *syncBuffer) {
	t.Helper()
	waitUntil(t, 15*time.Second, 50*time.Millisecond, "node "+nodeID+" online;\n"+agentOut.String(), func() bool {
		snap, err := svc.Node(nodeID)
		return err == nil && snap.Online
	})
}

func waitNodeOffline(t *testing.T, svc *core.Service, nodeID string) {
	t.Helper()
	waitUntil(t, 10*time.Second, 50*time.Millisecond, "node "+nodeID+" offline", func() bool {
		snap, err := svc.Node(nodeID)
		return err == nil && !snap.Online
	})
}

func waitRemoteDownloadDone(t *testing.T, svc *core.Service, nodeID, taskID string, agentOut *syncBuffer) {
	t.Helper()
	waitUntil(t, 20*time.Second, 50*time.Millisecond, "download "+taskID+"\nagent:\n"+agentOut.String(), func() bool {
		if snap, err := svc.Node(nodeID); err == nil {
			for _, dl := range snap.Downloads {
				if dl.TaskID == taskID {
					if dl.State == "done" {
						return true
					}
					if dl.State == "failed" || dl.State == "cancelled" {
						t.Fatalf("download %s ended in %s: %+v\nagent:\n%s", taskID, dl.State, dl.Error, agentOut.String())
					}
				}
			}
		}
		return false
	})
}

func waitRemoteServiceRunning(t *testing.T, svc *core.Service, nodeID, serviceID string, agentOut *syncBuffer) core.EngineState {
	t.Helper()
	var found core.EngineState
	waitUntil(t, 20*time.Second, 50*time.Millisecond, "remote service "+serviceID+" running\nagent:\n"+agentOut.String(), func() bool {
		if snap, err := svc.Node(nodeID); err == nil {
			for _, st := range snap.Services {
				if st.ServiceID == serviceID || serviceID == "" {
					if st.State == "running" {
						found = st
						return true
					}
					if st.State == "failed" {
						t.Fatalf("remote service %s failed: %+v\nagent:\n%s", serviceID, st.Error, agentOut.String())
					}
				}
			}
		}
		return false
	})
	return found
}

func waitRemoteJobDone(t *testing.T, svc *core.Service, nodeID, jobID string, agentOut *syncBuffer) {
	t.Helper()
	waitUntil(t, 45*time.Second, 100*time.Millisecond, "remote job "+jobID+"\nagent:\n"+agentOut.String(), func() bool {
		if snap, err := svc.Node(nodeID); err == nil {
			for _, job := range snap.Jobs {
				if job.Task.TaskId == jobID {
					if job.Task.State == "done" {
						return true
					}
					if job.Task.State == "failed" || job.Task.State == "cancelled" {
						t.Fatalf("remote job %s ended in %s: err=%+v exit=%+v\nagent:\n%s", jobID, job.Task.State, job.Task.Error, job.Task.Exit, agentOut.String())
					}
				}
			}
		}
		return false
	})
}

func waitAutoSyncedRemoteReport(t *testing.T, svc *core.Service, nodeID string, agentOut *syncBuffer) core.UnifiedReportSummary {
	t.Helper()
	var found core.UnifiedReportSummary
	waitUntil(t, 20*time.Second, 100*time.Millisecond, "auto-synced remote report\nagent:\n"+agentOut.String(), func() bool {
		if reports, err := svc.AllReports(); err == nil {
			for _, rep := range reports {
				if rep.IsRemote && rep.NodeID == nodeID {
					found = rep
					return true
				}
			}
		}
		return false
	})
	return found
}

func serveNodeFakeEngine(args []string) {
	if slices.Contains(args, "--version") {
		fmt.Println("prism-b10743-adfffbe")
		os.Exit(0)
	}
	o := parseFakeServerOpts(args, "8080", 4096)
	if o.alias == "" && o.modelPath != "" {
		o.alias = strings.TrimSuffix(filepath.Base(o.modelPath), filepath.Ext(o.modelPath))
	}
	chatTemplate := "{{ messages }}"
	if o.tmplFile != "" {
		if raw, err := os.ReadFile(o.tmplFile); err == nil {
			chatTemplate = string(raw)
		}
	}

	var mu sync.Mutex
	params := DefaultGeneration()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, map[string]any{"status": "ok"}) })
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = fmt.Fprint(w, "llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n")
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"data": []map[string]any{{"id": o.alias, "object": "model"}}})
	})
	mux.HandleFunc("/props", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"build_info": fakeBuildInfo, "total_slots": 1,
			"default_generation_settings": map[string]any{"n_ctx": o.nCtx},
			"model_path": o.modelPath, "chat_template": chatTemplate,
		})
	})
	mux.HandleFunc("/slots", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		cp := make(map[string]any, len(params))
		for k, v := range params {
			cp[k] = v
		}
		mu.Unlock()
		writeJSON(w, []map[string]any{{"id": 0, "is_processing": false, "n_ctx": o.nCtx, "params": cp}})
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
		maxTok, _ := body["max_tokens"].(float64)
		promptN := max(1, tokenCount(rendered))
		if len(rendered) > 1000 {
			promptN = 100
		}
		outText := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><circle cx="50" cy="50" r="40"/></svg>`
		compN, finishReason := tokenCount(outText), "stop"
		if int(maxTok) == 256 {
			outText, compN, finishReason = "fixture", 256, "length"
		}
		usage := map[string]any{"prompt_tokens": promptN, "completion_tokens": compN}
		timings := map[string]any{"cache_n": 0, "prompt_n": promptN, "prompt_ms": 400.0, "predicted_n": compN, "predicted_ms": 500.0}
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			writeSSE(w, flusher, map[string]any{
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": outText}, "finish_reason": finishReason}},
				"usage": usage, "timings": timings,
			})
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		writeJSON(w, map[string]any{
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": outText}, "finish_reason": finishReason}},
			"usage": usage, "timings": timings,
		})
	})
	if err := http.ListenAndServe(o.host+":"+o.port, mux); err != nil {
		os.Exit(1)
	}
}
