package mcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

type mcpMigWireFrame struct {
	ID     string           `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  *remote.RPCError `json:"error,omitempty"`
	Event  string           `json:"event,omitempty"`
	Data   json.RawMessage  `json:"data,omitempty"`
}

func withTestHubVersion(t *testing.T, ver string) {
	t.Helper()
	prev := core.Version
	core.Version = ver
	t.Cleanup(func() { core.Version = prev })
}

func newRealMCPMigrationEnv(t *testing.T, cliVersion string) (*core.Service, *Handler, remote.Hub, string) {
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
	startMCPTestV1Node(t, hub, tlsCfg, nodeID, cliVersion)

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
		"code": session.Code, "hostname": "mcp-gpu-v1", "os": "linux", "arch": "amd64",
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

func startMCPTestV1Node(t *testing.T, hub remote.Hub, tlsCfg *tls.Config, nodeID, cliVersion string) {
	t.Helper()
	conn, err := tls.Dial("tcp", hub.Addr(), tlsCfg)
	if err != nil {
		t.Fatalf("control v1 dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, _ = io.WriteString(conn, remote.HandshakeControlPrefix+"\n")
	hello, _ := json.Marshal(mcpMigWireFrame{
		Event: remote.EventHello,
		Data: json.RawMessage(fmt.Sprintf(
			`{"node_id":%q,"hostname":"mcp-gpu-v1","os":"linux","arch":"amd64","platform":"linux/amd64","cli_version":%q}`,
			nodeID, cliVersion,
		)),
	})
	_, _ = conn.Write(append(hello, '\n'))

	var writeMu sync.Mutex
	writeFrame := func(f mcpMigWireFrame) {
		raw, _ := json.Marshal(f)
		writeMu.Lock()
		defer writeMu.Unlock()
		_, _ = conn.Write(append(raw, '\n'))
	}
	go func() {
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var f mcpMigWireFrame
			if json.Unmarshal(line, &f) != nil {
				continue
			}
			if f.Event == remote.EventPing {
				writeFrame(mcpMigWireFrame{Event: remote.EventPong, Data: f.Data})
				continue
			}
			if f.Method == remote.MethodNodeMigrateRuntime {
				var raw map[string]any
				_ = json.Unmarshal(f.Params, &raw)
				action, _ := raw["action"].(string)
				migID, _ := raw["migration_id"].(string)
				switch action {
				case "stage_and_probe":
					go startMCPTestV2Candidate(t, hub.Addr(), tlsCfg, nodeID, migID)
					res, _ := json.Marshal(map[string]any{
						"migration_id": migID, "state": "candidate_started",
						"target_version": raw["target_version"], "running_service_ids": []string{},
					})
					writeFrame(mcpMigWireFrame{ID: f.ID, Result: res})
				case "switch_autostart":
					res, _ := json.Marshal(map[string]any{
						"migration_id": migID, "state": "autostart_switched",
						"autostart": map[string]any{"mode": "systemd", "installed": true},
					})
					writeFrame(mcpMigWireFrame{ID: f.ID, Result: res})
				case "rollback":
					res, _ := json.Marshal(map[string]any{"migration_id": migID, "state": "rolled_back"})
					writeFrame(mcpMigWireFrame{ID: f.ID, Result: res})
				}
				continue
			}
			if f.ID != "" {
				writeFrame(mcpMigWireFrame{ID: f.ID, Result: json.RawMessage(`{"ok":true}`)})
			}
		}
	}()
}

func startMCPTestV2Candidate(t *testing.T, hubAddr string, tlsCfg *tls.Config, nodeID, migID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := remote.DialControlV2(ctx, hubAddr, tlsCfg)
	if err != nil {
		return
	}
	t.Cleanup(func() { _ = conn.Close() })
	helloBytes, _ := json.Marshal(remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID: nodeID, Hostname: "mcp-gpu-v2", OS: "linux", Arch: "amd64",
			Platform: "linux/amd64", CLIVersion: "1.2.4",
		},
		ProtocolVersion: remote.ProtocolVersionV2,
		MigrationID:     migID,
	})
	_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello, MigrationID: migID, Data: helloBytes,
	})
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
			_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
				Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
				TerminalState: remote.RPCStateCompleted, Result: json.RawMessage(`{"ok":true}`),
			})
		}
	}
}

func TestNodeManageSchemaIncludesMigrateRuntime(t *testing.T) {
	h := NewHandler(nil)
	for _, tool := range h.Tools() {
		if tool.Name != "node_manage" {
			continue
		}
		props := tool.InputSchema["properties"].(map[string]any)
		action := props["action"].(map[string]any)
		enumVals := action["enum"].([]string)
		if !slices.Contains(enumVals, "migrate_runtime") || !slices.Contains(enumVals, "upgrade_cli") {
			t.Fatalf("node_manage action enum missing upgrade/migrate actions: %v", enumVals)
		}
		return
	}
	t.Fatal("node_manage tool not registered")
}

func TestNodeManageUpgradeCLIAndMigrateRuntimeReachHop2(t *testing.T) {
	withTestHubVersion(t, "1.2.4")

	t.Run("upgrade_cli_triggers_hop2_when_cli_current", func(t *testing.T) {
		_, h, hub, nodeID := newRealMCPMigrationEnv(t, "1.2.4")

		pre, isErr := callTool(t, h, "nodes_list", map[string]any{"node_id": nodeID})
		if isErr {
			t.Fatalf("nodes_list failed: %v", pre)
		}
		if pre["protocol_version"] != float64(1) || pre["needs_runtime_migration"] != true {
			t.Fatalf("expected v1 peer needing migration, got %v", pre)
		}

		res, isErr := callTool(t, h, "node_manage", map[string]any{
			"node_id": nodeID,
			"action":  "upgrade_cli",
		})
		if isErr {
			t.Fatalf("node_manage upgrade_cli failed: %v", res)
		}
		if res["cli_version"] != "1.2.4" {
			t.Fatalf("unexpected upgrade_cli result: %v", res)
		}
		active, ok := hub.Peer(nodeID)
		if _, isV2 := active.(remote.ControlV2Peer); !ok || !isV2 {
			t.Fatalf("expected v2 peer after upgrade_cli Hop 2, got ok=%v peer=%T", ok, active)
		}
		post, isErr := callTool(t, h, "nodes_list", map[string]any{"node_id": nodeID})
		if isErr || post["protocol_version"] != float64(2) || post["needs_runtime_migration"] == true {
			t.Fatalf("expected v2 snapshot after Hop 2, got isErr=%v payload=%v", isErr, post)
		}
		again, isErr := callTool(t, h, "node_manage", map[string]any{
			"node_id": nodeID,
			"action":  "upgrade_cli",
		})
		details, _ := again["details"].(map[string]any)
		if !isErr || again["code"] != "conflict" || details["reason"] != "node_upgrade_not_needed" {
			t.Fatalf("second upgrade_cli must return node_upgrade_not_needed, got isErr=%v res=%v", isErr, again)
		}
	})

	t.Run("migrate_runtime_invokes_hop2_directly", func(t *testing.T) {
		_, h, hub, nodeID := newRealMCPMigrationEnv(t, "1.2.4")

		res, isErr := callTool(t, h, "node_manage", map[string]any{
			"node_id":          nodeID,
			"action":           "migrate_runtime",
			"migration_id":     "mig-mcp-direct",
			"enable_autostart": true,
		})
		if isErr {
			t.Fatalf("node_manage migrate_runtime failed: %v", res)
		}
		if res["migration_id"] != "mig-mcp-direct" || res["state"] != "committed" || res["autostart_mode"] != "systemd" {
			t.Fatalf("unexpected migrate_runtime result: %v", res)
		}
		active, ok := hub.Peer(nodeID)
		if _, isV2 := active.(remote.ControlV2Peer); !ok || !isV2 {
			t.Fatalf("expected v2 peer after direct migrate_runtime, got ok=%v peer=%T", ok, active)
		}
	})
}
