package core

import (
	"bufio"
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"path/filepath"
	"testing"
	"time"
)

func TestUpgradeNodeControlV2MethodNotFoundReturnsActionableManualCommand(t *testing.T) {
	withHubVersion(t, "1.2.4")
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir: configDir, ListenAddr: "127.0.0.1:0", HTTPJoinAddr: "127.0.0.1:0", UDPJoinAddr: "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1", "localhost"}, CLIVersion: "1.2.4",
	})
	must(t, err)
	svc, err := New(context.Background(), Options{SettingsPath: filepath.Join(configDir, "settings.json"), RemoteHub: hub})
	must(t, err)
	t.Cleanup(func() { _ = svc.Shutdown(context.Background()) })

	nodeID, tlsCfg := pairRealTestNode(t, svc, hub, "0.0.46")
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	conn, err := remote.DialControlV2(dialCtx, hub.Addr(), tlsCfg)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	helloBytes, err := json.Marshal(remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID: nodeID, Hostname: "gpu-v0046", OS: "linux", Arch: "amd64",
			Platform: "linux/amd64", CLIVersion: "0.0.46",
		},
		ProtocolVersion: remote.ProtocolVersionV2,
	})
	must(t, err)
	must(t, remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello, Data: helloBytes,
	}))

	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(conn)
		for {
			frame, readErr := remote.ReadControlV2Frame(reader)
			if readErr != nil {
				return
			}
			switch frame.Type {
			case remote.ControlV2FramePing:
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FramePong, RequestID: frame.RequestID, Data: frame.Data,
				})
			case remote.ControlV2FrameRPCReq:
				if frame.Method == remote.MethodNodeCLIUpgrade {
					_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
						Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
						TerminalState: remote.RPCStateFailed,
						Error:         &remote.RPCError{Code: "method_not_found", Message: "unsupported RPC method: node.cli_upgrade"},
					})
					continue
				}
				result := json.RawMessage(`{}`)
				switch frame.Method {
				case remote.MethodNodePing:
					result = json.RawMessage(`{"ok":true,"cli_version":"0.0.46"}`)
				case remote.MethodNodeDeviceCheck:
					result = json.RawMessage(`{"snapshot":{"cpu_model":"Test CPU"}}`)
				case remote.MethodNodeAssetsScan:
					result = json.RawMessage(nodeAssetFixture)
				case remote.MethodNodeModelRootsGet:
					result = json.RawMessage(`{"primary_root":"/models","extra_roots":[]}`)
				}
				_ = remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
					Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
					TerminalState: remote.RPCStateCompleted, Result: result,
				})
			}
		}
	}()
	t.Cleanup(func() { _ = conn.Close(); <-done })

	waitForRemoteNodeState(t, svc, nodeID, func(s NodeSnapshot) bool {
		return s.Online && s.ProtocolVersion == remote.ProtocolVersionV2 && s.Record.CLIVersion == "0.0.46"
	})

	_, apiErr := svc.UpgradeNode(context.Background(), nodeID)
	wantCmd := NodeManualInstallOnlyCommandForOS("1.2.4", "linux")
	if apiErr == nil || apiErr.Code != "cli_upgrade_unsupported" || apiErr.Details["manual_command"] != wantCmd || apiErr.Details["state_dir_unknown"] != true || apiErr.Details["reason"] != "legacy_agent" {
		t.Fatalf("UpgradeNode on v0.0.46 Control v2 method_not_found = %+v, want cli_upgrade_unsupported with manual_command=%q, state_dir_unknown=true, reason=legacy_agent", apiErr, wantCmd)
	}
}
