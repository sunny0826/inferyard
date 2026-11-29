package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

type lanReadyPayload struct {
	Code           string   `json:"code"`
	FormattedCode  string   `json:"formatted_code"`
	HubAddr        string   `json:"hub_addr"`
	HTTPJoinAddr   string   `json:"http_join_addr"`
	UDPAddr        string   `json:"udp_addr"`
	LANHosts       []string `json:"lan_hosts"`
	CLICommand     string   `json:"cli_command"`
	UnixCommand    string   `json:"unix_command"`
	WindowsCommand string   `json:"windows_command"`
	ExpiresAt      string   `json:"expires_at"`
}

func requireLANE2E(t *testing.T) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("INFERYARD_LAN_E2E")) != "1" {
		t.Skip("set INFERYARD_LAN_E2E=1 (or run `mise run test:studio:e2e:lan`) to execute real-machine LAN broadcast E2E")
	}
}

func parseEnvDuration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func isFakeIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 198 && (ip4[1]&0xfe) == 18
}

func isIgnoredWindowsVEthernet(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(lower, "vethernet") {
		return false
	}
	for _, token := range []string{"wsl", "default switch", "dockernat", "nat"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// TestRemoteNodeHostInterfacesAndHyperVFilter verifies live host candidate selection
// on real network interfaces (including preserving Windows Hyper-V External Virtual
// Switches while excluding WSL/Default Switch/DockerNAT and Fake-IP TUN adapters).
func TestRemoteNodeHostInterfacesAndHyperVFilter(t *testing.T) {
	requireLANE2E(t)

	hub, err := remote.NewHub(remote.HubConfig{
		DataDir:    filepath.Join(t.TempDir(), "hub-ifaces"),
		ListenAddr: ":0",
		CLIVersion: "0.0.25",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hub.Close() }()

	session, err := hub.StartPairingSession(context.Background(), remote.PairingSessionOptions{})
	if err != nil {
		t.Fatalf("StartPairingSession: %v", err)
	}

	candidateSet := make(map[string]bool, len(session.Candidates))
	for _, cand := range session.Candidates {
		candidateSet[cand.Host] = true
		if ip := net.ParseIP(cand.Host); ip != nil {
			if isFakeIPv4(ip) {
				t.Fatalf("Fake-IP TUN address leaked into pairing candidates: %s", cand.Host)
			}
			if ip.IsLinkLocalUnicast() {
				t.Fatalf("link-local address leaked into pairing candidates: %s", cand.Host)
			}
		}
	}
	t.Logf("OS=%s/%s detected pairing candidates: %+v", runtime.GOOS, runtime.GOARCH, session.Candidates)

	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("net.Interfaces: %v", err)
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		var ipv4s []string
		for _, addr := range addrs {
			ip, _, parseErr := net.ParseCIDR(addr.String())
			if parseErr != nil {
				continue
			}
			ip4 := ip.To4()
			if ip4 == nil {
				continue
			}
			ipv4s = append(ipv4s, ip4.String())
			if runtime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(iface.Name), "vethernet") {
				if isIgnoredWindowsVEthernet(iface.Name) {
					if candidateSet[ip4.String()] {
						t.Errorf("ignored Hyper-V internal vEthernet %q (%s) should be excluded from candidates", iface.Name, ip4.String())
					}
				} else if !ip4.IsLinkLocalUnicast() && !isFakeIPv4(ip4) && !candidateSet[ip4.String()] {
					t.Errorf("Hyper-V external vEthernet %q (%s) must be preserved in candidates", iface.Name, ip4.String())
				}
			}
		}
		if len(ipv4s) > 0 {
			t.Logf("  iface %-32q flags=%v ipv4=%v", iface.Name, iface.Flags, ipv4s)
		}
	}
}

// TestRemoteNodeLANRealBroadcast runs a real-machine cross-host LAN zero-IP UDP
// broadcast pairing + mTLS agent verification.
//
// Manual usage (from repo root):
//
//	mise run test:studio:e2e:lan
//
// Then run the printed zero-IP `inferyard join <CODE> --state-dir <tmp> --no-autostart`
// command on a second physical/LAN machine (e.g. a Windows host on the same subnet).
//
// Optional environment variables:
//   - INFERYARD_LAN_HUB_PORT: override hub/UDP port (default 48860 for zero-IP)
//   - INFERYARD_LAN_READY_FILE: write pairing session JSON here once Hub is listening
//   - INFERYARD_LAN_PEER_CMD: shell command to invoke remote peer automatically;
//     supports {code}, {formatted_code}, {hub_ip}, {hub_port}, {udp_port}
//   - INFERYARD_LAN_WAIT_TIMEOUT: wait timeout for remote join request (default 3m)
//   - INFERYARD_LAN_AGENT_TIMEOUT: wait timeout for mTLS agent online (default 60s)
//   - INFERYARD_LAN_SKIP_AGENT=1: stop after pairing approval without waiting for `inferyard agent run`
func TestRemoteNodeLANRealBroadcast(t *testing.T) {
	requireLANE2E(t)

	cliPath := ResolveCLI(t)
	env := NewEnv(t, cliPath)
	hubDir := filepath.Join(t.TempDir(), "hub-lan")

	listenAddr := ""
	udpAddr := ""
	if rawPort := strings.TrimSpace(os.Getenv("INFERYARD_LAN_HUB_PORT")); rawPort != "" {
		listenAddr = ":" + rawPort
		udpAddr = ":" + rawPort
	}

	hub, err := remote.NewHub(remote.HubConfig{
		DataDir:     hubDir,
		ListenAddr:  listenAddr,
		UDPJoinAddr: udpAddr,
		CLIVersion:  "0.0.25",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	env.Options.RemoteHub = hub
	svc, err := core.New(context.Background(), env.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = svc.Shutdown(ctx)
	}()

	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	if apiErr != nil {
		t.Fatalf("StartNodePairing: %+v", apiErr)
	}

	var lanHosts []string
	for _, cand := range session.Candidates {
		if ip := net.ParseIP(cand.Host); ip != nil && !ip.IsLoopback() {
			lanHosts = append(lanHosts, cand.Host)
		}
	}
	if len(lanHosts) == 0 {
		t.Fatalf("no non-loopback LAN candidate hosts detected; candidates=%+v", session.Candidates)
	}

	udpProvider, ok := hub.(interface{ UDPAddr() string })
	if !ok || udpProvider.UDPAddr() == "" {
		t.Fatalf("UDP discovery listener did not bind on Hub (port 48860 busy?)")
	}
	_, hubPort, err := net.SplitHostPort(hub.Addr())
	if err != nil {
		t.Fatalf("parse hub addr %q: %v", hub.Addr(), err)
	}
	_, udpPort, err := net.SplitHostPort(udpProvider.UDPAddr())
	if err != nil {
		t.Fatalf("parse udp addr %q: %v", udpProvider.UDPAddr(), err)
	}
	if listenAddr == "" && udpPort == fmt.Sprint(remote.DefaultHubPort) {
		expectedZeroIP := "inferyard join " + session.FormattedCode
		if session.CLICommand != expectedZeroIP {
			t.Fatalf("expected zero-IP CLI command %q on default port %d, got %q", expectedZeroIP, remote.DefaultHubPort, session.CLICommand)
		}
	}

	// Verify single-port HTTP join script mux over a real LAN IP.
	primaryLAN := lanHosts[0]
	verifyJoinScripts(t, net.JoinHostPort(primaryLAN, hubPort), session.Code)

	ready := lanReadyPayload{
		Code:           session.Code,
		FormattedCode:  session.FormattedCode,
		HubAddr:        hub.Addr(),
		HTTPJoinAddr:   hub.HTTPJoinAddr(),
		UDPAddr:        udpProvider.UDPAddr(),
		LANHosts:       lanHosts,
		CLICommand:     session.CLICommand,
		UnixCommand:    session.UnixCommand,
		WindowsCommand: session.WindowsCommand,
		ExpiresAt:      session.ExpiresAt.Format(time.RFC3339),
	}
	if readyPath := strings.TrimSpace(os.Getenv("INFERYARD_LAN_READY_FILE")); readyPath != "" {
		raw, err := json.MarshalIndent(ready, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(readyPath, append(raw, '\n'), 0o600); err != nil {
			t.Fatalf("write INFERYARD_LAN_READY_FILE: %v", err)
		}
	}

	t.Logf("\n=== LAN REAL E2E HUB READY ===\n"+
		"Code:         %s\n"+
		"Hub Addr:     %s (UDP: %s)\n"+
		"LAN Hosts:    %v\n"+
		"Zero-IP Cmd:  %s\n"+
		"Unix Install: %s\n"+
		"Win Install:  %s\n"+
		"Run on another physical/LAN machine:\n"+
		"  inferyard join %s --state-dir <tmp-dir> --no-autostart\n"+
		"===============================",
		session.FormattedCode,
		hub.Addr(),
		udpProvider.UDPAddr(),
		lanHosts,
		session.CLICommand,
		session.UnixCommand,
		session.WindowsCommand,
		session.FormattedCode,
	)

	peerErrCh := make(chan error, 1)
	var peerOut []byte
	if peerCmdTemplate := strings.TrimSpace(os.Getenv("INFERYARD_LAN_PEER_CMD")); peerCmdTemplate != "" {
		replacer := strings.NewReplacer(
			"{code}", session.Code,
			"{formatted_code}", session.FormattedCode,
			"{hub_ip}", primaryLAN,
			"{hub_port}", hubPort,
			"{udp_port}", udpPort,
		)
		expanded := replacer.Replace(peerCmdTemplate)
		t.Logf("Launching INFERYARD_LAN_PEER_CMD: %s", expanded)
		go func() {
			var cmd *exec.Cmd
			if runtime.GOOS == "windows" {
				cmd = exec.Command("powershell.exe", "-NoProfile", "-Command", expanded)
			} else {
				cmd = exec.Command("sh", "-c", expanded)
			}
			var runErr error
			peerOut, runErr = cmd.CombinedOutput()
			peerErrCh <- runErr
		}()
	}

	waitTimeout := parseEnvDuration("INFERYARD_LAN_WAIT_TIMEOUT", 3*time.Minute)
	deadline := time.Now().Add(waitTimeout)
	var pairReq remote.PairingRequest
	for time.Now().Before(deadline) {
		if pending := svc.PendingPairingRequests(); len(pending) > 0 {
			pairReq = pending[0]
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pairReq.RequestID == "" {
		t.Fatalf("timed out after %s waiting for remote LAN peer to join code %s", waitTimeout, session.FormattedCode)
	}

	t.Logf("Received LAN pairing request: hostname=%q os=%s arch=%s source_ip=%s source_hint=%q hardware=%q",
		pairReq.Hostname, pairReq.OS, pairReq.Arch, pairReq.SourceIP, pairReq.SourceHint, pairReq.HardwareSummary)

	if strings.TrimSpace(os.Getenv("INFERYARD_LAN_ALLOW_LOOPBACK")) != "1" {
		srcIP := net.ParseIP(strings.TrimSpace(pairReq.SourceIP))
		if srcIP == nil || srcIP.IsLoopback() {
			t.Fatalf("expected non-loopback cross-host LAN SourceIP, got %q", pairReq.SourceIP)
		}
	}

	creds, apiErr := svc.DecideNodePairing(remote.PairingDecision{
		RequestID:   pairReq.RequestID,
		Option:      remote.PairingApprove,
		DisplayName: "LAN-Real-E2E-Peer",
	})
	if apiErr != nil {
		t.Fatalf("DecideNodePairing: %+v", apiErr)
	}
	t.Logf("Approved LAN peer node_id=%s; waiting for mTLS agent online...", creds.NodeID)

	if strings.TrimSpace(os.Getenv("INFERYARD_LAN_SKIP_AGENT")) != "1" {
		agentTimeout := parseEnvDuration("INFERYARD_LAN_AGENT_TIMEOUT", 60*time.Second)
		onlineDeadline := time.Now().Add(agentTimeout)
		online := false
		for time.Now().Before(onlineDeadline) {
			if snap, err := svc.Node(creds.NodeID); err == nil && snap.Online {
				online = true
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if !online {
			t.Fatalf("LAN peer %s did not come online via `inferyard agent run` within %s", creds.NodeID, agentTimeout)
		}

		snap, _ := svc.Node(creds.NodeID)
		if !strings.Contains(snap.Record.Platform, "/") {
			t.Fatalf("expected normalized os/arch platform, got %q", snap.Record.Platform)
		}
		devResp, apiErr := svc.RefreshNodeDevice(context.Background(), creds.NodeID)
		if apiErr != nil || len(devResp.Snapshot) == 0 {
			t.Fatalf("cross-host RefreshNodeDevice failed: resp=%+v err=%#v", devResp, apiErr)
		}
		t.Logf("Cross-host mTLS RPC succeeded: platform=%s snapshot_keys=%d", snap.Record.Platform, len(devResp.Snapshot))
	}

	if strings.TrimSpace(os.Getenv("INFERYARD_LAN_PEER_CMD")) != "" {
		select {
		case peerErr := <-peerErrCh:
			if peerErr != nil {
				t.Fatalf("INFERYARD_LAN_PEER_CMD failed: %v\noutput:\n%s", peerErr, string(peerOut))
			}
		case <-time.After(15 * time.Second):
			t.Logf("INFERYARD_LAN_PEER_CMD still exiting after verification completed")
		}
	}
}
