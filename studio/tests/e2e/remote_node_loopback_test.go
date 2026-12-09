package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"inferyard/studio/internal/remote"
)

func TestRemoteNodeGoHubPythonAgentLoopback(t *testing.T) {
	allowParallel(t)
	env, svc, hub, stateDir, agentHostDir := setupLoopbackHub(t, "0.0.24")

	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	if apiErr != nil {
		t.Fatalf("StartNodePairing: %+v", apiErr)
	}
	verifyJoinScripts(t, hub.HTTPJoinAddr(), session.Code)

	udpProvider, ok := hub.(interface{ UDPAddr() string })
	if !ok || udpProvider.UDPAddr() == "" {
		t.Fatalf("expected active UDP discovery listener on hub")
	}
	_, udpPort, err := net.SplitHostPort(udpProvider.UDPAddr())
	if err != nil {
		t.Fatal(err)
	}
	nodeID := runJoinAndApprove(
		t, sharedInferyarddBinary(t),
		[]string{"node", "join", session.FormattedCode, "--discover-port", udpPort, "--state-dir", stateDir, "--no-autostart"},
		svc.PendingPairingRequests,
		func(reqID string) (string, error) {
			creds, decErr := svc.DecideNodePairing(remote.PairingDecision{
				RequestID: reqID, Option: remote.PairingApprove, DisplayName: "Loopback-Py-Node",
			})
			if decErr != nil {
				return "", fmt.Errorf("%+v", decErr)
			}
			return creds.NodeID, nil
		},
	)

	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, chunk := range []string{"data: hello\n\n", "data: world\n\n"} {
			_, _ = io.WriteString(w, chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer sseServer.Close()
	parsedSSE, _ := url.Parse(sseServer.URL)
	ssePort, _ := strconv.Atoi(parsedSSE.Port())
	allowAgentTunnelPort(t, stateDir, ssePort)

	agentCmd, cancelAgent, agentOut := startLoopbackNodeAgent(t, env.CLIPath, stateDir, hub.Addr(), agentHostDir)
	defer func() {
		cancelAgent()
		_ = agentCmd.Wait()
	}()
	waitNodeOnline(t, svc, nodeID, agentOut)

	snap, _ := svc.Node(nodeID)
	if snap.ProtocolVersion != remote.ProtocolVersionV2 {
		t.Fatalf("expected Go inferyardd Control v2 peer, got protocol version %d", snap.ProtocolVersion)
	}
	if !strings.Contains(snap.Record.Platform, "/") {
		t.Fatalf("expected normalized goos/goarch platform, got %q", snap.Record.Platform)
	}
	devResp, apiErr := svc.RefreshNodeDevice(context.Background(), nodeID)
	if apiErr != nil || len(devResp.Snapshot) == 0 {
		t.Fatalf("RefreshNodeDevice failed: resp=%+v err=%#v\nagent output:\n%s", devResp, apiErr, agentOut.String())
	}

	tunnel, apiErr := svc.OpenNodeTunnel(context.Background(), remote.OpenTunnelRequest{
		NodeID: nodeID, ServiceID: "sse-test-svc", RemotePort: ssePort,
	})
	if apiErr != nil {
		t.Fatalf("OpenNodeTunnel: %+v", apiErr)
	}
	tunnelResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", tunnel.LocalPort))
	if err != nil {
		t.Fatalf("GET via tunnel: %v", err)
	}
	defer tunnelResp.Body.Close()
	scanner := bufio.NewScanner(tunnelResp.Body)
	var lines []string
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	if got := strings.Join(lines, "|"); got != "data: hello|data: world" {
		t.Fatalf("unexpected tunneled SSE payload: %q", got)
	}

	fallbackHub, err := remote.NewHub(remote.HubConfig{
		DataDir: filepath.Join(t.TempDir(), "hub-no-udp"), ListenAddr: "127.0.0.1:0",
		UDPJoinAddr: "127.0.0.1:99999", CandidateHosts: []string{"127.0.0.1"}, CLIVersion: "0.0.24",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fallbackHub.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fallbackHub.Close() }()
	fbSession, err := fallbackHub.StartPairingSession(context.Background(), remote.PairingSessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fbSession.CLICommand, "--hub "+fallbackHub.Addr()) {
		t.Fatalf("expected fallback CLICommand to include --hub %s, got %q", fallbackHub.Addr(), fbSession.CLICommand)
	}
	fbStateDir := filepath.Join(t.TempDir(), "fb-agent-state")
	runJoinAndApprove(
		t, sharedInferyarddBinary(t),
		[]string{"node", "join", fbSession.FormattedCode, "--hub", fallbackHub.Addr(), "--state-dir", fbStateDir, "--no-autostart"},
		fallbackHub.PendingPairingRequests,
		func(reqID string) (string, error) {
			creds, decErr := fallbackHub.DecidePairing(remote.PairingDecision{
				RequestID: reqID, Option: remote.PairingApprove, DisplayName: "Fallback-Node",
			})
			return creds.NodeID, decErr
		},
	)
}

func verifyJoinScripts(t *testing.T, httpJoinAddr, code string) {
	t.Helper()
	joinURL := fmt.Sprintf("http://%s/%s", httpJoinAddr, code)
	status, unixScript := httpGetBody(t, joinURL)
	if status != http.StatusOK || !strings.Contains(string(unixScript), code) {
		t.Fatalf("unexpected unix join script: status=%d body=%s", status, string(unixScript))
	}
	psReq, _ := http.NewRequest(http.MethodGet, joinURL, nil)
	psReq.Header.Set("User-Agent", "WindowsPowerShell/5.1")
	winResp, err := http.DefaultClient.Do(psReq)
	if err != nil || winResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /%s (PowerShell UA) failed: resp=%v err=%v", code, winResp, err)
	}
	winScript, err := io.ReadAll(winResp.Body)
	_ = winResp.Body.Close()
	if err != nil || !strings.Contains(string(winScript), code) {
		t.Fatalf("unexpected windows join script: err=%v body=%s", err, string(winScript))
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"[void][scriptblock]::Create([Console]::In.ReadToEnd())")
		cmd.Stdin = strings.NewReader(string(winScript))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("powershell join script syntax check failed: %v\n%s", err, string(out))
		}
		return
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(string(unixScript))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sh -n join script syntax check failed: %v\n%s", err, string(out))
	}
}

func allowAgentTunnelPort(t *testing.T, stateDir string, port int) {
	t.Helper()
	cfgPath := filepath.Join(stateDir, "agent_config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read agent_config.json: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse agent_config.json: %v", err)
	}
	cfg["allowed_tunnel_ports"] = []int{port}
	writeJSONFile(t, cfgPath, cfg)
}
