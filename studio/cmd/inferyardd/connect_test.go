package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestNodeConnectFlagParsingAndRejectsTestOnlyFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer

	for _, badArgs := range [][]string{
		{"node", "connect", "--version-override", "9.9.9"},
		{"node", "connect", "--sleep-helper"},
		{"node", "connect", "--probe-timeout", "0s"},
		{"node", "connect", "--probe-timeout", "-2s"},
		{"node", "connect", "extra-positional"},
		{"node", "connect", "--state-dir", t.TempDir()},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(badArgs, &stdout, &stderr); code != 1 {
			t.Fatalf("run(%v) exit=%d, want 1 (stderr=%q)", badArgs, code, stderr.String())
		}
	}

	stderr.Reset()
	cfg, ok := parseNodeConnectFlags([]string{
		"--state-dir", "/tmp/custom-node",
		"--migration-id", "mig-parse-1",
		"--probe-timeout", "15s",
	}, &stderr)
	if !ok {
		t.Fatalf("expected valid node connect flags to parse, stderr=%q", stderr.String())
	}
	if cfg.stateDir != "/tmp/custom-node" || cfg.migrationID != "mig-parse-1" || cfg.probeTimeout != 15*time.Second {
		t.Fatalf("unexpected parsed connect flags: %+v", cfg)
	}
}

func TestInferyarddNodeConnectSubprocessSmoke(t *testing.T) {
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir:        t.TempDir(),
		ListenAddr:     "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	if err := hub.Start(context.Background()); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	events, unsub := hub.SubscribeEvents()
	t.Cleanup(unsub)

	stateDir := t.TempDir()
	nodeID := pairForConnectSmoke(t, hub, events, stateDir)

	binName := "inferyardd"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build inferyardd: %v\n%s", err, string(out))
	}

	// 1. Subprocess candidate with no active v1 peer must exit non-zero cleanly.
	rejectCmd := exec.Command(binPath, "node", "connect", "--state-dir", stateDir, "--migration-id", "mig-cli-reject", "--probe-timeout", "2s")
	if out, err := rejectCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected rejected candidate to exit non-zero, output=%s", string(out))
	}

	// 2. Direct connect inheriting INFERYARD_NODE_STATE_DIR (without --state-dir).
	connectCmd := exec.Command(binPath, "node", "connect")
	connectCmd.Env = append(os.Environ(), "INFERYARD_NODE_STATE_DIR="+stateDir)
	var stderrBuf bytes.Buffer
	connectCmd.Stderr = &stderrBuf
	if err := connectCmd.Start(); err != nil {
		t.Fatalf("start inferyardd node connect: %v", err)
	}
	var waitErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		waitErr = connectCmd.Wait()
	}()
	t.Cleanup(func() {
		select {
		case <-done:
			return
		default:
		}
		_ = connectCmd.Process.Kill()
		<-done
	})

	waitConnectSmokeEvent(t, events, remote.HubEventPeerConnected)
	peer, ok := hub.Peer(nodeID)
	if !ok {
		t.Fatalf("expected peer %s connected; stderr=%s", nodeID, stderrBuf.String())
	}
	var ping struct {
		OK              bool   `json:"ok"`
		NodeID          string `json:"node_id"`
		ProtocolVersion int    `json:"protocol_version"`
		CLIVersion      string `json:"cli_version"`
	}
	if err := peer.Call(context.Background(), remote.MethodNodePing, map[string]any{}, &ping); err != nil {
		t.Fatalf("node.ping over inferyardd node connect: %v", err)
	}
	if !ping.OK || ping.NodeID != nodeID || ping.ProtocolVersion != 2 || strings.TrimSpace(ping.CLIVersion) == "" {
		t.Fatalf("unexpected ping reply: %+v", ping)
	}

	_ = connectCmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
		if waitErr != nil {
			t.Fatalf("expected clean exit on SIGTERM, got %v (stderr=%s)", waitErr, stderrBuf.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for inferyardd node connect shutdown; stderr=%s", stderrBuf.String())
	}

	// 3. Explicit --hub overrides unreachable hub_addrs in agent_config.json.
	waitConnectSmokeEvent(t, events, remote.HubEventPeerDisconnected)
	overrideHubAddrsInConfig(t, stateDir, []string{"127.0.0.1:1"})
	hubCmd := exec.Command(binPath, "node", "connect", "--state-dir", stateDir, "--hub", hub.Addr())
	var hubStderr bytes.Buffer
	hubCmd.Stderr = &hubStderr
	if err := hubCmd.Start(); err != nil {
		t.Fatalf("start inferyardd node connect --hub: %v", err)
	}
	hubDone := make(chan struct{})
	go func() { defer close(hubDone); _ = hubCmd.Wait() }()
	t.Cleanup(func() {
		select {
		case <-hubDone:
			return
		default:
		}
		_ = hubCmd.Process.Kill()
		<-hubDone
	})
	waitConnectSmokeEvent(t, events, remote.HubEventPeerConnected)
	if _, ok := hub.Peer(nodeID); !ok {
		t.Fatalf("expected peer %s connected via --hub override; stderr=%s", nodeID, hubStderr.String())
	}
	_ = hubCmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-hubDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for --hub inferyardd shutdown; stderr=%s", hubStderr.String())
	}
}

func overrideHubAddrsInConfig(t *testing.T, stateDir string, addrs []string) {
	t.Helper()
	cfgPath := filepath.Join(stateDir, "agent_config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read agent_config.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode agent_config.json: %v", err)
	}
	doc["hub_addrs"] = addrs
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal agent_config.json: %v", err)
	}
	if err := os.WriteFile(cfgPath, append(out, '\n'), 0o600); err != nil {
		t.Fatalf("write agent_config.json: %v", err)
	}
}

func pairForConnectSmoke(t *testing.T, hub remote.Hub, events <-chan remote.HubEvent, stateDir string) string {
	t.Helper()
	session, err := hub.StartPairingSession(context.Background(), remote.PairingSessionOptions{TTL: time.Minute})
	if err != nil {
		t.Fatalf("StartPairingSession: %v", err)
	}
	conn, err := tls.Dial("tcp", hub.Addr(), &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("dial pairing: %v", err)
	}
	defer func() { _ = conn.Close() }()

	hello, _ := json.Marshal(map[string]any{"code": session.Code, "hostname": "cli-smoke", "platform": runtime.GOOS + "/" + runtime.GOARCH})
	if _, err := io.WriteString(conn, remote.HandshakePairPrefix+"\n"+string(hello)+"\n"); err != nil {
		t.Fatalf("write pair hello: %v", err)
	}
	ev := waitConnectSmokeEvent(t, events, remote.HubEventPairingRequested)
	if _, err := hub.DecidePairing(remote.PairingDecision{RequestID: ev.Pairing.RequestID, Option: remote.PairingApprove}); err != nil {
		t.Fatalf("DecidePairing: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read pair resp: %v", err)
	}
	var resp struct {
		OK            bool   `json:"ok"`
		NodeID        string `json:"node_id"`
		CACertPEM     string `json:"ca_cert_pem"`
		ClientCertPEM string `json:"client_cert_pem"`
		ClientKeyPEM  string `json:"client_key_pem"`
	}
	if err := json.Unmarshal(line, &resp); err != nil || !resp.OK {
		t.Fatalf("bad pair response: %s (err=%v)", string(line), err)
	}
	cfg, _ := json.MarshalIndent(map[string]any{
		"schema_version":       1,
		"node_id":              resp.NodeID,
		"hub_addrs":            []string{hub.Addr()},
		"ca_sha256":            hub.CASha256(),
		"allowed_tunnel_ports": []int{},
	}, "", "  ")
	for name, body := range map[string][]byte{
		"agent_config.json": append(cfg, '\n'),
		"ca.pem":            []byte(resp.CACertPEM),
		"client.pem":        []byte(resp.ClientCertPEM),
		"client.key":        []byte(resp.ClientKeyPEM),
	} {
		if err := os.WriteFile(filepath.Join(stateDir, name), body, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return resp.NodeID
}

func waitConnectSmokeEvent(t *testing.T, events <-chan remote.HubEvent, want remote.HubEventType) remote.HubEvent {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev := <-events:
			if ev.Type == want {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for event %q", want)
		}
	}
}
