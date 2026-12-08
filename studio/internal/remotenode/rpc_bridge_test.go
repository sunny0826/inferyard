package remotenode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

const bridgeCancelLogEnv = "INFERYARD_REMOTENODE_BRIDGE_CANCEL_LOG"

func runBridgeHelperProcess() {
	if len(os.Args) != 5 || os.Args[1] != "-m" || os.Args[2] != "inferyard.node.rpc_bridge" || os.Args[3] != "--state-dir" {
		os.Exit(3)
	}
	stateDir := os.Args[4]
	if !filepath.IsAbs(stateDir) {
		os.Exit(4)
	}
	var (
		writeMu  sync.Mutex
		cancelMu sync.Mutex
		inflight = make(map[string]context.CancelFunc)
	)
	writeLine := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(raw, '\n'))
		writeMu.Unlock()
	}
	reader := bufio.NewReaderSize(os.Stdin, 64*1024)
	for {
		line, err := readBridgeLine(reader)
		if len(line) > 0 {
			var msg struct {
				ID       string          `json:"id"`
				CancelID string          `json:"cancel_id"`
				Method   string          `json:"method"`
				Params   json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) == nil {
				if msg.CancelID != "" {
					if logPath := os.Getenv(bridgeCancelLogEnv); logPath != "" {
						_ = os.WriteFile(logPath, []byte(msg.CancelID+"\n"), 0o600)
					}
					cancelMu.Lock()
					cancelFn := inflight[msg.CancelID]
					cancelMu.Unlock()
					if cancelFn != nil {
						cancelFn()
					}
					continue
				}
				switch msg.Method {
				case remote.MethodNodeDeviceCheck:
					writeLine(map[string]any{
						"event": remote.EventDeviceUpdated,
						"data":  map[string]any{"source": "bridge", "state_dir": stateDir},
					})
					writeLine(map[string]any{
						"id": msg.ID,
						"result": map[string]any{
							"ok":        true,
							"pid":       os.Getpid(),
							"state_dir": stateDir,
						},
					})
				case remote.MethodNodeAssetsScan:
					writeLine(map[string]any{
						"id": msg.ID,
						"error": map[string]any{
							"code":    "scan_failed",
							"message": "simulated failure",
							"details": map[string]any{"reason": "disk_offline"},
						},
					})
				case remote.MethodServiceStart:
					var p struct {
						ServiceID  string `json:"service_id"`
						PID        int64  `json:"pid"`
						StartTicks int64  `json:"start_ticks"`
						Port       int    `json:"port"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					dir := filepath.Join(stateDir, "services", p.ServiceID)
					_ = os.MkdirAll(dir, 0o700)
					receipt := map[string]any{
						"service_id":  p.ServiceID,
						"status":      "running",
						"state":       "running",
						"pid":         p.PID,
						"start_ticks": p.StartTicks,
						"port":        p.Port,
						"endpoint":    fmt.Sprintf("http://127.0.0.1:%d", p.Port),
					}
					raw, _ := json.Marshal(receipt)
					_ = os.WriteFile(filepath.Join(dir, "receipt.json"), append(raw, '\n'), 0o600)
					writeLine(map[string]any{"id": msg.ID, "result": receipt})
				case remote.MethodJobStart:
					reqCtx, cancel := context.WithCancel(context.Background())
					cancelMu.Lock()
					inflight[msg.ID] = cancel
					cancelMu.Unlock()
					writeLine(map[string]any{
						"event": remote.EventJobProgress,
						"data":  map[string]any{"job_id": "job-1", "pct": 50},
					})
					go func(id string) {
						<-reqCtx.Done()
						cancelMu.Lock()
						delete(inflight, id)
						cancelMu.Unlock()
						writeLine(map[string]any{
							"id":    id,
							"error": map[string]any{"code": "cancelled", "message": "bridge cancelled " + id},
						})
					}(msg.ID)
				case remote.MethodWorkspaceClean:
					var p struct {
						Crash bool `json:"crash"`
					}
					if json.Unmarshal(msg.Params, &p) == nil && p.Crash {
						os.Exit(1)
					}
					writeLine(map[string]any{"id": msg.ID, "result": map[string]any{"cleaned": true}})
				default:
					writeLine(map[string]any{
						"id":    msg.ID,
						"error": map[string]any{"code": "method_not_found", "message": msg.Method},
					})
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func TestPythonRPCBridgeRequestErrorEventCancelAndClose(t *testing.T) {
	h := startPairedHubHarness(t)
	echoProc := startStandaloneEchoProc(t)
	cancelLogPath := filepath.Join(t.TempDir(), "cancel.log")
	t.Setenv(bridgeHelperEnv, "1")
	t.Setenv(bridgeCancelLogEnv, cancelLogPath)

	// Record python_executable in migration.json to verify priority #2 auto-discovery.
	migDoc := map[string]any{
		"migration_id":      "mig-bridge-1",
		"state":             "committed",
		"python_executable": os.Args[0],
	}
	rawMig, _ := json.MarshalIndent(migDoc, "", "  ")
	if err := os.WriteFile(filepath.Join(h.stateDir, MigrationFileName), append(rawMig, '\n'), 0o600); err != nil {
		t.Fatalf("write migration.json: %v", err)
	}

	agent, err := NewAgent(AgentOptions{StateDir: h.stateDir, InitialBackoff: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	if agent.bridge.IsRunning() {
		t.Fatal("expected PythonRPCBridge to spawn lazily, not on NewAgent")
	}

	agentCtx, cancelAgent := context.WithCancel(context.Background())
	var agentErr error
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		agentErr = agent.Run(agentCtx)
	}()
	t.Cleanup(func() {
		cancelAgent()
		<-agentDone
	})

	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	peer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected active peer")
	}
	v2Peer := peer.(remote.ControlV2Peer)

	// 1. Bridged request/response + forwarded event.
	var devRes struct {
		OK       bool   `json:"ok"`
		PID      int    `json:"pid"`
		StateDir string `json:"state_dir"`
	}
	if err := v2Peer.Call(context.Background(), remote.MethodNodeDeviceCheck, map[string]any{}, &devRes); err != nil {
		t.Fatalf("bridged node.device_check failed: %v", err)
	}
	if !devRes.OK || devRes.PID <= 0 || devRes.StateDir != h.stateDir || !agent.bridge.IsRunning() {
		t.Fatalf("unexpected device_check result: %+v running=%v", devRes, agent.bridge.IsRunning())
	}
	waitPeerEventName(t, h.events, remote.EventDeviceUpdated)

	// 2. Structured RPC error propagation including details.
	var scanIgnored map[string]any
	scanErr := v2Peer.Call(context.Background(), remote.MethodNodeAssetsScan, map[string]any{}, &scanIgnored)
	var rpcErr *remote.RPCError
	if !errors.As(scanErr, &rpcErr) || rpcErr.Code != "scan_failed" || rpcErr.Details["reason"] != "disk_offline" {
		t.Fatalf("expected structured scan_failed RPCError, got %v", scanErr)
	}

	// 3. Bridged service.start writes receipt.json -> immediately visible to service.list & OpenTunnel.
	var startRes map[string]any
	if err := v2Peer.Call(context.Background(), remote.MethodServiceStart, map[string]any{
		"service_id":  "svc-bridged",
		"pid":         echoProc.pid,
		"start_ticks": echoProc.startTicks,
		"port":        echoProc.port,
	}, &startRes); err != nil {
		t.Fatalf("bridged service.start failed: %v", err)
	}
	var listRes struct {
		Services []ServiceRecord `json:"services"`
	}
	if err := v2Peer.Call(context.Background(), remote.MethodServiceList, map[string]any{}, &listRes); err != nil {
		t.Fatalf("service.list after bridged start: %v", err)
	}
	if len(listRes.Services) != 1 || listRes.Services[0].ServiceID != "svc-bridged" || listRes.Services[0].Status != "running" {
		t.Fatalf("unexpected service.list after bridged start: %+v", listRes.Services)
	}
	tunInfo, err := h.hub.OpenTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID: h.nodeID, ServiceID: "svc-bridged", RemotePort: echoProc.port,
	})
	if err != nil {
		t.Fatalf("OpenTunnel for bridged service: %v", err)
	}
	t.Cleanup(func() { _ = h.hub.CloseTunnel(tunInfo.TunnelID) })
	tunConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tunInfo.LocalPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial bridged service tunnel: %v", err)
	}
	defer func() { _ = tunConn.Close() }()
	assertEchoRoundTrip(t, tunConn, []byte("bridged-service-tunnel"))

	// 4. rpc_cancel forwards cancel_id to bridge and reaches terminal cancelled state.
	const cancelReqID = "req-bridge-cancel-1"
	jobErrCh := make(chan error, 1)
	go func() {
		var ignored map[string]any
		jobErrCh <- v2Peer.CallWithID(context.Background(), cancelReqID, remote.MethodJobStart, map[string]any{}, &ignored)
	}()
	waitPeerEventName(t, h.events, remote.EventJobProgress)
	termState, err := v2Peer.Cancel(context.Background(), cancelReqID)
	if err != nil || termState != remote.RPCStateCancelled {
		t.Fatalf("v2Peer.Cancel = (%q, %v), want cancelled", termState, err)
	}
	if jobErr := <-jobErrCh; jobErr == nil {
		t.Fatal("expected cancelled job.start call to return error")
	}
	loggedCancel, err := os.ReadFile(cancelLogPath)
	if err != nil || strings.TrimSpace(string(loggedCancel)) != cancelReqID {
		t.Fatalf("expected bridge cancel_id %q logged, got %q (err=%v)", cancelReqID, string(loggedCancel), err)
	}

	// 5. Unexpected bridge exit respawns lazily on next call.
	var crashIgnored map[string]any
	if err := v2Peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{"crash": true}, &crashIgnored); err == nil {
		t.Fatal("expected crashed bridge call to fail")
	}
	var devRes2 struct {
		OK  bool `json:"ok"`
		PID int  `json:"pid"`
	}
	if err := v2Peer.Call(context.Background(), remote.MethodNodeDeviceCheck, map[string]any{}, &devRes2); err != nil {
		t.Fatalf("post-crash respawn node.device_check failed: %v", err)
	}
	if !devRes2.OK || devRes2.PID == devRes.PID {
		t.Fatalf("expected respawned bridge with new PID; old=%d new=%d", devRes.PID, devRes2.PID)
	}

	// 6. Clean agent shutdown closes bridge without harming standalone services.
	cancelAgent()
	<-agentDone
	if agentErr != nil {
		t.Fatalf("agent shutdown error: %v", agentErr)
	}
	if agent.bridge.IsRunning() {
		t.Fatal("expected bridge stopped after Agent.Run exit")
	}
	if !echoProc.isAlive() {
		t.Fatal("standalone service must remain alive after bridge close")
	}
}

func TestPythonExecutableResolutionPriorityAndUnavailable(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("mkdir stateDir: %v", err)
	}

	makeFakeBin := func(rel string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		return p
	}

	pyExplicit := makeFakeBin("explicit/python")
	pyMig := makeFakeBin("mig/python")
	pyCfg := makeFakeBin("cfg/python")
	pyEnv := makeFakeBin("env/python")
	uvBin := makeFakeBin("uvhome/bin/uv")
	pyName := "python3"
	if runtime.GOOS == "windows" {
		pyName = "python.exe"
	}
	pyUVSibling := makeFakeBin(filepath.Join("uvhome", "bin", pyName))

	t.Setenv(pythonEnvVar, pyEnv)
	t.Setenv("UV_TOOL_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("HOME", filepath.Join(root, "empty-home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "empty-home"))
	t.Setenv("PATH", "")

	// Write migration.json with python_executable and verify MarkMigrationCommitted preserves it.
	migPath := filepath.Join(stateDir, MigrationFileName)
	rawMig, _ := json.Marshal(map[string]any{"migration_id": "mig-p1", "state": "candidate_started", "python_executable": pyMig})
	if err := os.WriteFile(migPath, rawMig, 0o600); err != nil {
		t.Fatalf("write migration.json: %v", err)
	}
	if err := MarkMigrationCommitted(stateDir, "mig-p1"); err != nil {
		t.Fatalf("MarkMigrationCommitted: %v", err)
	}
	if got := readJSONStringField(migPath, "python_executable"); got != pyMig {
		t.Fatalf("MarkMigrationCommitted lost python_executable: got %q want %q", got, pyMig)
	}

	// Priority 1: explicit PythonExecutable.
	got, err := ResolvePythonExecutable(PythonRPCBridgeOptions{
		StateDir: stateDir, PythonExecutable: pyExplicit, ConfigPythonExecutable: pyCfg, UVPath: uvBin,
	})
	if err != nil || got != pyExplicit {
		t.Fatalf("priority 1 got (%q, %v), want %q", got, err, pyExplicit)
	}

	// Priority 2a: migration.json python_executable.
	got, err = ResolvePythonExecutable(PythonRPCBridgeOptions{
		StateDir: stateDir, ConfigPythonExecutable: pyCfg, UVPath: uvBin,
	})
	if err != nil || got != pyMig {
		t.Fatalf("priority 2a got (%q, %v), want %q", got, err, pyMig)
	}

	// Priority 2b: agent_config.json python_executable.
	_ = os.Remove(migPath)
	got, err = ResolvePythonExecutable(PythonRPCBridgeOptions{
		StateDir: stateDir, ConfigPythonExecutable: pyCfg, UVPath: uvBin,
	})
	if err != nil || got != pyCfg {
		t.Fatalf("priority 2b got (%q, %v), want %q", got, err, pyCfg)
	}

	// Priority 3: INFERYARD_PYTHON env var.
	got, err = ResolvePythonExecutable(PythonRPCBridgeOptions{StateDir: stateDir, UVPath: uvBin})
	if err != nil || got != pyEnv {
		t.Fatalf("priority 3 got (%q, %v), want %q", got, err, pyEnv)
	}

	// Priority 4: uv_path sibling python.
	t.Setenv(pythonEnvVar, "")
	got, err = ResolvePythonExecutable(PythonRPCBridgeOptions{StateDir: stateDir, UVPath: uvBin})
	if err != nil || got != pyUVSibling {
		t.Fatalf("priority 4 got (%q, %v), want %q", got, err, pyUVSibling)
	}

	// Unavailable when nothing resolves -> clear python_runtime_unavailable RPCError.
	bridge := NewPythonRPCBridge(PythonRPCBridgeOptions{StateDir: stateDir})
	if _, rpcErr := bridge.Call(context.Background(), "req-unavail", remote.MethodNodeDeviceCheck, nil); rpcErr == nil || rpcErr.Code != "python_runtime_unavailable" {
		t.Fatalf("expected python_runtime_unavailable RPCError, got %+v", rpcErr)
	}

	// ResolveStateDir converts relative paths to absolute paths.
	relResolved, err := ResolveStateDir(filepath.Join(".", "relative-node-state"))
	if err != nil || !filepath.IsAbs(relResolved) {
		t.Fatalf("expected absolute stateDir for relative input, got %q (err=%v)", relResolved, err)
	}
}

func waitPeerEventName(t *testing.T, events <-chan remote.HubEvent, eventName string) remote.HubEvent {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev := <-events:
			if ev.Type == remote.HubEventPeerEvent && ev.EventName == eventName {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for peer event %q", eventName)
		}
	}
}
