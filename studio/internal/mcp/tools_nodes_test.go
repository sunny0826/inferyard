package mcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func withTestHubVersion(t *testing.T, ver string) {
	t.Helper()
	prev := core.Version
	core.Version = ver
	t.Cleanup(func() { core.Version = prev })
}

func newRealMCPV2NodeEnv(t *testing.T, cliVersion string) (*core.Service, *Handler, remote.Hub, string) {
	t.Helper()
	configDir := filepath.Join(t.TempDir(), "config")
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir: configDir, ListenAddr: "127.0.0.1:0", HTTPJoinAddr: "127.0.0.1:0", UDPJoinAddr: "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1", "localhost"}, CLIVersion: "1.2.4",
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	svc, err := core.New(context.Background(), core.Options{
		SettingsPath: filepath.Join(configDir, "settings.json"),
		RemoteHub:    hub,
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Shutdown(context.Background()) })

	nodeID, tlsCfg := pairMCPTestNode(t, svc, hub, cliVersion)
	startMCPTestV2Node(t, hub.Addr(), tlsCfg, nodeID, cliVersion)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if snap, apiErr := svc.Node(nodeID); apiErr == nil && snap.Online {
			return svc, NewHandler(svc), hub, nodeID
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for node %s online", nodeID)
	return nil, nil, nil, ""
}

func pairMCPTestNode(t *testing.T, svc *core.Service, hub remote.Hub, cliVersion string) (string, *tls.Config) {
	t.Helper()
	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	if apiErr != nil {
		t.Fatalf("StartNodePairing: %+v", apiErr)
	}
	conn, err := tls.Dial("tcp", hub.Addr(), &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("pair dial: %v", err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, remote.HandshakePairPrefix+"\n")
	hello, _ := json.Marshal(map[string]any{
		"code": session.Code, "hostname": "mcp-gpu-v2", "os": "linux", "arch": "amd64",
		"platform": "linux/amd64", "cli_version": cliVersion,
	})
	_, _ = conn.Write(append(hello, '\n'))

	var reqID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if reqs := svc.PendingPairingRequests(); len(reqs) > 0 {
			reqID = reqs[0].RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("timed out waiting for pending pairing request")
	}
	if _, apiErr := svc.DecideNodePairing(remote.PairingDecision{
		RequestID: reqID, Option: remote.PairingApprove, DisplayName: "MCP GPU",
	}); apiErr != nil {
		t.Fatalf("DecideNodePairing: %+v", apiErr)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read pair response: %v", err)
	}
	var resp struct {
		OK            bool   `json:"ok"`
		NodeID        string `json:"node_id"`
		CACertPEM     string `json:"ca_cert_pem"`
		ClientCertPEM string `json:"client_cert_pem"`
		ClientKeyPEM  string `json:"client_key_pem"`
	}
	if err := json.Unmarshal(line, &resp); err != nil || !resp.OK || resp.NodeID == "" {
		t.Fatalf("pair response failed: %v %s", err, string(line))
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(resp.CACertPEM))
	cert, err := tls.X509KeyPair([]byte(resp.ClientCertPEM), []byte(resp.ClientKeyPEM))
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}
	return resp.NodeID, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      pool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{cert},
	}
}

func startMCPTestV2Node(t *testing.T, hubAddr string, tlsCfg *tls.Config, nodeID, cliVersion string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := remote.DialControlV2(ctx, hubAddr, tlsCfg)
	if err != nil {
		t.Fatalf("DialControlV2: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	helloBytes, _ := json.Marshal(remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID: nodeID, Hostname: "mcp-gpu-v2", OS: "linux", Arch: "amd64",
			Platform: "linux/amd64", CLIVersion: cliVersion,
		},
		ProtocolVersion: remote.ProtocolVersionV2,
	})
	if err := remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello, Data: helloBytes,
	}); err != nil {
		t.Fatalf("WriteControlV2Frame(hello): %v", err)
	}
	go func() {
		reader := bufio.NewReader(conn)
		for {
			frame, err := remote.ReadControlV2Frame(reader)
			if err != nil {
				return
			}
			switch frame.Type {
			case remote.ControlV2FramePing:
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FramePong, RequestID: frame.RequestID, Data: frame.Data,
				})
			case remote.ControlV2FrameRPCReq:
				result := json.RawMessage(`{"ok":true}`)
				if frame.Method == remote.MethodNodePing {
					result, _ = json.Marshal(map[string]any{"ok": true, "cli_version": cliVersion, "protocol_version": remote.ProtocolVersionV2})
				}
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
					TerminalState: remote.RPCStateCompleted, Result: result,
				})
			}
		}
	}()
}

func TestNodeManageSchemaExposesActiveActionsAndExcludesRetiredMigration(t *testing.T) {
	h := NewHandler(nil)
	toolNames := make(map[string]ToolMeta)
	for _, tool := range h.Tools() {
		toolNames[tool.Name] = tool
	}
	for _, required := range []string{"nodes_list", "nodes_probe", "node_manage", "node_remove"} {
		if _, ok := toolNames[required]; !ok {
			t.Fatalf("missing required node tool %q", required)
		}
	}

	manage := toolNames["node_manage"]
	props := manage.InputSchema["properties"].(map[string]any)
	action := props["action"].(map[string]any)
	enumVals := action["enum"].([]string)
	for _, want := range []string{"rename", "upgrade_cli", "get_roots", "add_model_root", "remove_model_root", "set_workspace"} {
		if !slices.Contains(enumVals, want) {
			t.Fatalf("node_manage action enum missing %q: %v", want, enumVals)
		}
	}
	if slices.Contains(enumVals, "migrate_runtime") {
		t.Fatalf("node_manage action enum must not expose retired migrate_runtime: %v", enumVals)
	}
	for _, retired := range []string{"target_version", "migration_id", "proxy", "probe_timeout_s", "enable_autostart"} {
		if _, exists := props[retired]; exists {
			t.Fatalf("node_manage schema must not expose retired parameter %q", retired)
		}
	}
}

func TestNodeManageControlV2ActionsAndRetiredMigrationRejected(t *testing.T) {
	withTestHubVersion(t, "1.2.4")
	_, h, _, nodeID := newRealMCPV2NodeEnv(t, "1.2.4")

	snap, isErr := callTool(t, h, "nodes_list", map[string]any{"node_id": nodeID})
	if isErr {
		t.Fatalf("nodes_list failed: %v", snap)
	}
	if snap["protocol_version"] != float64(2) {
		t.Fatalf("expected protocol_version=2, got %v", snap)
	}
	if _, hasMig := snap["needs_runtime_migration"]; hasMig {
		t.Fatalf("NodeSnapshot must not expose retired needs_runtime_migration field: %v", snap)
	}

	rejected, isErr := callTool(t, h, "node_manage", map[string]any{
		"node_id": nodeID,
		"action":  "migrate_runtime",
	})
	if !isErr || rejected["code"] != "invalid_request" {
		t.Fatalf("retired migrate_runtime action must fail with invalid_request, got isErr=%v res=%v", isErr, rejected)
	}

	upg, isErr := callTool(t, h, "node_manage", map[string]any{
		"node_id": nodeID,
		"action":  "upgrade_cli",
	})
	details, _ := upg["details"].(map[string]any)
	if !isErr || upg["code"] != "conflict" || details["reason"] != "node_upgrade_not_needed" {
		t.Fatalf("up-to-date v2 upgrade_cli must return node_upgrade_not_needed, got isErr=%v res=%v", isErr, upg)
	}

	probe, isErr := callTool(t, h, "nodes_probe", map[string]any{"node_id": nodeID})
	if isErr || probe["online"] != true {
		t.Fatalf("nodes_probe failed: isErr=%v res=%v", isErr, probe)
	}

	removed, isErr := callTool(t, h, "node_remove", map[string]any{"node_id": nodeID, "confirm": true})
	if isErr || removed["removed"] != true {
		t.Fatalf("node_remove failed: isErr=%v res=%v", isErr, removed)
	}
}
