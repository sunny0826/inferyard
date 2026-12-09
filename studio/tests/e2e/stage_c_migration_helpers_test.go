package e2e

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

type stageCEchoProc struct {
	pid        int64
	startTicks int64
	port       int
}

func (p *stageCEchoProc) isAlive() bool {
	same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: p.pid, StartTicks: p.startTicks})
	return err == nil && same
}

type stageCProc struct {
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	exited  chan struct{}
	exitErr error
	out     *syncBuffer
}

func (p *stageCProc) waitExited(t *testing.T, timeout time.Duration) error {
	t.Helper()
	select {
	case <-p.exited:
		return p.exitErr
	case <-time.After(timeout):
		t.Fatalf("timed out after %s waiting for exit;\noutput:\n%s", timeout, p.out.String())
		return nil
	}
}

type stageCHarness struct {
	stateDir     string
	autostartDir string
	settingsPath string
	svc          *core.Service
	hub          remote.Hub
	migHub       remote.MigrationHub
	nodeID       string
	echo         *stageCEchoProc
	pyAgent      *stageCProc
}

func inferyarddBinName() string {
	if runtime.GOOS == "windows" {
		return "inferyardd.exe"
	}
	return "inferyardd"
}

func buildRealInferyardd(t *testing.T, outDir, targetVersion string) string {
	t.Helper()
	binPath := filepath.Join(outDir, inferyarddBinName())
	cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+targetVersion, "-o", binPath, "./cmd/inferyardd")
	cmd.Dir = filepath.Join(repoRoot(t), "studio")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build inferyardd failed: %v\n%s", err, string(out))
	}
	return binPath
}

func resolveWorkspacePython(t *testing.T) (string, []string) {
	t.Helper()
	project := filepath.Join(repoRoot(t), "cli")
	for _, cand := range []string{
		filepath.Join(project, ".venv", "bin", "python"),
		filepath.Join(project, ".venv", "Scripts", "python.exe"),
	} {
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	cliDir := filepath.Dir(ResolveCLI(t))
	for _, name := range []string{"python", "python3", "python.exe"} {
		if cand := filepath.Join(cliDir, name); fileExists(cand) {
			return cand, nil
		}
	}
	uv, err := resolvePath("uv")
	if err != nil {
		skipOrFailOnCI(t, "workspace python interpreter not available")
	}
	return uv, []string{"run", "--frozen", "--project", project, "python"}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func startManagedSubprocess(t *testing.T, env []string, argv ...string) *stageCProc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if len(env) > 0 {
		cmd.Env = env
	}
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start subprocess %v: %v", argv, err)
	}
	proc := &stageCProc{cmd: cmd, cancel: cancel, exited: make(chan struct{}), out: out}
	go func() {
		defer close(proc.exited)
		proc.exitErr = cmd.Wait()
	}()
	t.Cleanup(func() {
		select {
		case <-proc.exited:
			return
		default:
		}
		cancel()
		select {
		case <-proc.exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-proc.exited
		}
	})
	return proc
}

func startStageCManifestProc(t *testing.T, argv []string) *stageCProc {
	t.Helper()
	return startManagedSubprocess(t, nil, argv...)
}

func startStageCEchoServer(t *testing.T, pyExe string, pyPrefix []string, runnerPath string) *stageCEchoProc {
	t.Helper()
	args := append(append([]string(nil), pyPrefix...), runnerPath, "--mode", "echo")
	cmd := exec.Command(pyExe, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("echo stdout pipe: %v", err)
	}
	out := &syncBuffer{}
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start echo subprocess: %v", err)
	}
	exited := make(chan struct{})
	var exitErr error
	go func() { defer close(exited); exitErr = cmd.Wait() }()
	t.Cleanup(func() {
		select {
		case <-exited:
			return
		default:
		}
		_ = cmd.Process.Kill()
		<-exited
	})
	lineCh := make(chan string, 1)
	go func() {
		if sc := bufio.NewScanner(stdout); sc.Scan() {
			lineCh <- strings.TrimSpace(sc.Text())
		}
	}()
	var ready struct {
		Port int   `json:"port"`
		PID  int64 `json:"pid"`
	}
	select {
	case line := <-lineCh:
		if err := json.Unmarshal([]byte(line), &ready); err != nil || ready.Port <= 0 || ready.PID <= 0 {
			t.Fatalf("invalid echo ready line %q: err=%v stderr=%s", line, err, out.String())
		}
	case <-exited:
		t.Fatalf("echo subprocess exited early: %v\n%s", exitErr, out.String())
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for echo server;\n%s", out.String())
	}
	ticks, err := proctree.StartTicks(ready.PID)
	if err != nil || ticks <= 0 {
		t.Fatalf("proctree.StartTicks(%d): ticks=%d err=%v", ready.PID, ticks, err)
	}
	return &stageCEchoProc{pid: ready.PID, startTicks: ticks, port: ready.Port}
}

func writeStageCServiceReceipt(t *testing.T, stateDir, serviceID string, pid, startTicks int64, port int) {
	t.Helper()
	dir := filepath.Join(stateDir, "services", serviceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir service dir: %v", err)
	}
	logPath := filepath.Join(dir, "engine.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("create engine.log: %v", err)
	}
	ep := fmt.Sprintf("http://127.0.0.1:%d", port)
	writeJSONFile(t, filepath.Join(dir, "receipt.json"), map[string]any{
		"service_id": serviceID, "status": "running", "state": "running",
		"pid": pid, "start_ticks": startTicks, "port": port, "requested_port": 0,
		"log_path": logPath, "started_at": time.Now().UTC().Format(time.RFC3339),
		"finished_at": nil, "endpoint_url": ep, "endpoint": ep,
		"model": "stage-c-model.gguf", "model_name": "StageCModel",
		"engine": "llama-cpp", "engine_name": "llama.cpp", "engine_path": "llama-server",
		"family": "llama-cpp", "adapter": "llama_cpp", "context_size": 4096,
		"lan_access": false, "gpu_layers": nil, "threads": nil, "extra_args": []string{},
		"command": "llama-server", "ready_timeout": 180.0, "served_model": "stage-c-echo",
		"memory_bytes": nil, "exit_code": nil, "crashed": false, "forced_termination_reason": nil,
	})
}

func pairStageCNodeIntoStateDir(t *testing.T, svc *core.Service, hub remote.Hub, stateDir string) string {
	t.Helper()
	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	if apiErr != nil {
		t.Fatalf("StartNodePairing: %+v", apiErr)
	}
	conn, err := tls.Dial("tcp", hub.Addr(), &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("dial pairing TLS: %v", err)
	}
	defer func() { _ = conn.Close() }()
	hello, _ := json.Marshal(map[string]any{
		"code": session.Code, "hostname": "stage-c-py-node", "os": runtime.GOOS,
		"arch": runtime.GOARCH, "platform": runtime.GOOS + "/" + runtime.GOARCH, "cli_version": "0.0.44",
	})
	if _, err := io.WriteString(conn, remote.HandshakePairPrefix+"\n"+string(hello)+"\n"); err != nil {
		t.Fatalf("write pairing hello: %v", err)
	}
	var reqID string
	waitUntil(t, 5*time.Second, 20*time.Millisecond, "pending pairing request", func() bool {
		if reqs := svc.PendingPairingRequests(); len(reqs) > 0 {
			reqID = reqs[0].RequestID
			return true
		}
		return false
	})
	if _, apiErr := svc.DecideNodePairing(remote.PairingDecision{
		RequestID: reqID, Option: remote.PairingApprove, DisplayName: "Initial Stage C Node",
	}); apiErr != nil {
		t.Fatalf("DecideNodePairing: %+v", apiErr)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read pairing response: %v", err)
	}
	var resp struct {
		OK            bool   `json:"ok"`
		NodeID        string `json:"node_id"`
		CACertPEM     string `json:"ca_cert_pem"`
		ClientCertPEM string `json:"client_cert_pem"`
		ClientKeyPEM  string `json:"client_key_pem"`
	}
	if err := json.Unmarshal(line, &resp); err != nil || !resp.OK || resp.NodeID == "" {
		t.Fatalf("pairing failed: %s (err=%v)", string(line), err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("mkdir custom state dir: %v", err)
	}
	writeJSONFile(t, filepath.Join(stateDir, "agent_config.json"), map[string]any{
		"schema_version": 1, "node_id": resp.NodeID, "display_name": "Initial Stage C Node",
		"hub_addrs": []string{hub.Addr()}, "ca_sha256": hub.CASha256(),
		"ca_file": "ca.pem", "client_cert_file": "client.pem", "client_key_file": "client.key",
		"autostart_mode": "none", "allowed_tunnel_ports": []int{},
	})
	for name, content := range map[string]string{
		"ca.pem": resp.CACertPEM, "client.pem": resp.ClientCertPEM, "client.key": resp.ClientKeyPEM,
	} {
		if err := os.WriteFile(filepath.Join(stateDir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return resp.NodeID
}

func setupStageCHarness(t *testing.T, targetVersion string, failSwitch bool) *stageCHarness {
	t.Helper()
	return setupStageCHarnessWithMode(t, targetVersion, failSwitch, "default")
}

func setupStageCHarnessWithMode(t *testing.T, targetVersion string, failSwitch bool, autostartMode string) *stageCHarness {
	t.Helper()
	env, svc, hub, _, agentHostDir := setupLoopbackHub(t, targetVersion)
	migHub, ok := hub.(remote.MigrationHub)
	if !ok {
		t.Fatal("remote Hub does not implement MigrationHub")
	}
	root := evalPath(t.TempDir())
	stateDir, autostartDir, binDir := filepath.Join(root, "custom-node-state"), filepath.Join(root, "isolated-autostart"), filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	builtBin := buildRealInferyardd(t, binDir, targetVersion)
	pyExe, pyPrefix := resolveWorkspacePython(t)
	runnerPath := filepath.Join(repoRoot(t), "studio", "tests", "e2e", "stage_c_agent_runner.py")

	echo := startStageCEchoServer(t, pyExe, pyPrefix, runnerPath)
	nodeID := pairStageCNodeIntoStateDir(t, svc, hub, stateDir)
	writeStageCServiceReceipt(t, stateDir, "svc-llama", echo.pid, echo.startTicks, echo.port)

	t.Cleanup(func() {
		cleanupCandidateFromMigrationFile(stateDir)
		cleanupAgentPIDFile(stateDir)
	})
	argv := append(append([]string{pyExe}, pyPrefix...), runnerPath,
		"--mode", "agent", "--state-dir", stateDir, "--hub", hub.Addr(),
		"--autostart-dir", autostartDir, "--binary-path", builtBin, "--target-version", targetVersion,
		"--autostart-mode", autostartMode,
	)
	if failSwitch {
		argv = append(argv, "--fail-switch-autostart")
	}
	pyEnv := withEnvOverride(os.Environ(), "PYTHONPATH", agentHostDir+string(os.PathListSeparator)+filepath.Join(repoRoot(t), "cli", "src"))
	pyEnv = withEnvOverride(pyEnv, "PYTHONUNBUFFERED", "1")
	pyAgent := startManagedSubprocess(t, pyEnv, argv...)

	waitNodeOnline(t, svc, nodeID, pyAgent.out)
	if peer, ok := hub.Peer(nodeID); !ok {
		t.Fatal("expected online v1 peer after startup")
	} else if _, isV2 := peer.(remote.ControlV2Peer); isV2 {
		t.Fatalf("expected initial peer to be Python v1, got %T", peer)
	}
	return &stageCHarness{
		stateDir: stateDir, autostartDir: autostartDir, settingsPath: env.Settings,
		svc: svc, hub: hub, migHub: migHub, nodeID: nodeID, echo: echo, pyAgent: pyAgent,
	}
}

func cleanupAgentPIDFile(stateDir string) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "agent.pid"))
	if err != nil {
		return
	}
	var pid int64
	if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &pid); scanErr != nil || pid <= 1 {
		return
	}
	if ticks, err := proctree.StartTicks(pid); err == nil && ticks > 0 {
		terminateVerifiedPID(pid, ticks, 2*time.Second)
	}
}

func terminateVerifiedPID(pid, ticks int64, grace time.Duration) bool {
	if same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: pid, StartTicks: ticks}); err != nil || !same {
		return true
	}
	_ = proctree.SignalPID(pid, syscall.SIGTERM)
	for deadline := time.Now().Add(grace); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: pid, StartTicks: ticks}); err != nil || !same {
			return true
		}
	}
	_ = proctree.SignalPID(pid, os.Kill)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if same, err := (proctree.Ops{}).SameProcess(proctree.Identity{PID: pid, StartTicks: ticks}); err != nil || !same {
			return true
		}
	}
	return false
}

func cleanupCandidateFromMigrationFile(stateDir string) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "migration.json"))
	if err != nil {
		return
	}
	var doc struct {
		CandidatePID        int64 `json:"candidate_pid"`
		CandidateStartTicks int64 `json:"candidate_start_ticks"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	if doc.CandidatePID > 0 && doc.CandidateStartTicks > 0 {
		terminateVerifiedPID(doc.CandidatePID, doc.CandidateStartTicks, 2*time.Second)
	}
}

func stopVerifiedProcess(t *testing.T, pid, ticks int64) {
	t.Helper()
	if !terminateVerifiedPID(pid, ticks, 5*time.Second) {
		t.Fatalf("process pid=%d ticks=%d did not exit", pid, ticks)
	}
}
