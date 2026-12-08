package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/remote"
	"io"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type migTestWireFrame struct {
	ID     string           `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  *remote.RPCError `json:"error,omitempty"`
	Event  string           `json:"event,omitempty"`
	Data   json.RawMessage  `json:"data,omitempty"`
}

type migTestEnv struct {
	svc      *Service
	hub      remote.Hub
	migHub   remote.MigrationHub
	nodeID   string
	tlsCfg   *tls.Config
	echoAddr string
	echoPort int
	v1       *migTestV1Node
}

type migV1Hooks struct {
	cliVersion string
	onStage    func(raw map[string]any, migID string) (runningIDs []string, rpcErr *remote.RPCError)
	onSwitch   func(raw map[string]any, migID string) (mode string, rpcErr *remote.RPCError)
}

type migTestV1Node struct {
	conn        *tls.Conn
	writeMu     sync.Mutex
	mu          sync.Mutex
	actions     []string
	stageParams map[string]any
	rollbacks   []map[string]any
	done        chan struct{}
	tunnelCount atomic.Int64
}

type migTestV2Candidate struct {
	conn        *tls.Conn
	highTx      chan remote.ControlV2Frame
	acks        chan remote.ControlV2MigrationAck
	stopOnce    sync.Once
	stopCh      chan struct{}
	done        chan struct{}
	tunnelCount atomic.Int64
}

func startMigEchoServer(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), ln.Addr().(*net.TCPAddr).Port
}

func dialMigReverseTunnel(hubAddr string, tlsCfg *tls.Config, streamID, targetAddr string) {
	remoteSvc, err := net.Dial("tcp", targetAddr)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := remote.DialTunnelV1(ctx, hubAddr, tlsCfg, streamID)
	if err != nil {
		_ = remoteSvc.Close()
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(stream, remoteSvc) }()
	go func() { defer wg.Done(); _, _ = io.Copy(remoteSvc, stream) }()
	wg.Wait()
	_ = stream.Close()
	_ = remoteSvc.Close()
}

func assertMigEcho(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	writeErr := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		writeErr <- err
	}()
	got := make([]byte, len(payload))
	_, err := io.ReadFull(conn, got)
	must(t, err)
	must(t, <-writeErr)
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo payload mismatch: got %q want %q", got, payload)
	}
}

func pairRealTestNode(t *testing.T, svc *Service, hub remote.Hub, cliVersion string) (string, *tls.Config) {
	t.Helper()
	if cliVersion == "" {
		cliVersion = "1.2.3"
	}
	session, apiErr := svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{})
	mustAPI(t, apiErr)

	conn, err := tls.Dial("tcp", hub.Addr(), &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	must(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, remote.HandshakePairPrefix+"\n")
	must(t, err)
	hello, _ := json.Marshal(map[string]any{
		"code": session.Code, "hostname": "gpu-v1", "os": "linux", "arch": "amd64",
		"platform": "linux/amd64", "cli_version": cliVersion,
	})
	_, err = conn.Write(append(hello, '\n'))
	must(t, err)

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
	_, apiErr = svc.DecideNodePairing(remote.PairingDecision{
		RequestID: reqID, Option: remote.PairingApprove, DisplayName: "Initial GPU",
	})
	mustAPI(t, apiErr)

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	must(t, err)
	var resp struct {
		OK            bool   `json:"ok"`
		NodeID        string `json:"node_id"`
		CACertPEM     string `json:"ca_cert_pem"`
		ClientCertPEM string `json:"client_cert_pem"`
		ClientKeyPEM  string `json:"client_key_pem"`
	}
	must(t, json.Unmarshal(line, &resp))
	if !resp.OK || resp.NodeID == "" {
		t.Fatalf("pairing failed: %s", string(line))
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(resp.CACertPEM)) {
		t.Fatal("failed to parse issued CA cert")
	}
	cert, err := tls.X509KeyPair([]byte(resp.ClientCertPEM), []byte(resp.ClientKeyPEM))
	must(t, err)
	return resp.NodeID, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      pool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{cert},
	}
}

func startMigV1Node(t *testing.T, hub remote.Hub, tlsCfg *tls.Config, nodeID, echoAddr string, hooks migV1Hooks) *migTestV1Node {
	t.Helper()
	cliVer := hooks.cliVersion
	if cliVer == "" {
		cliVer = "1.2.3"
	}
	conn, err := tls.Dial("tcp", hub.Addr(), tlsCfg)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = io.WriteString(conn, remote.HandshakeControlPrefix+"\n")
	must(t, err)
	hello, _ := json.Marshal(migTestWireFrame{
		Event: remote.EventHello,
		Data: json.RawMessage(fmt.Sprintf(
			`{"node_id":%q,"hostname":"gpu-v1","os":"linux","arch":"amd64","platform":"linux/amd64","cli_version":%q}`,
			nodeID, cliVer,
		)),
	})
	_, err = conn.Write(append(hello, '\n'))
	must(t, err)

	node := &migTestV1Node{conn: conn, done: make(chan struct{})}
	reader := bufio.NewReader(conn)
	go func() {
		defer close(node.done)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var frame migTestWireFrame
			if json.Unmarshal(line, &frame) != nil {
				continue
			}
			node.handleFrame(hub.Addr(), tlsCfg, echoAddr, frame, hooks)
		}
	}()
	return node
}

func (n *migTestV1Node) writeFrame(frame migTestWireFrame) {
	raw, err := json.Marshal(frame)
	if err != nil {
		return
	}
	n.writeMu.Lock()
	defer n.writeMu.Unlock()
	_, _ = n.conn.Write(append(raw, '\n'))
}

func (n *migTestV1Node) handleFrame(hubAddr string, tlsCfg *tls.Config, echoAddr string, frame migTestWireFrame, hooks migV1Hooks) {
	if frame.Event == remote.EventPing {
		n.writeFrame(migTestWireFrame{Event: remote.EventPong, Data: frame.Data})
		return
	}
	if frame.Event == remote.EventOpenTunnel && echoAddr != "" {
		var req struct {
			StreamID string `json:"stream_id"`
		}
		if json.Unmarshal(frame.Data, &req) == nil && req.StreamID != "" {
			n.tunnelCount.Add(1)
			go dialMigReverseTunnel(hubAddr, tlsCfg, req.StreamID, echoAddr)
		}
		return
	}
	switch frame.Method {
	case remote.MethodNodePing:
		cliVer := hooks.cliVersion
		if cliVer == "" {
			cliVer = "1.2.3"
		}
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: json.RawMessage(fmt.Sprintf(`{"ok":true,"cli_version":%q}`, cliVer))})
	case remote.MethodNodeDeviceCheck:
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: json.RawMessage(`{"snapshot":{"cpu_model":"Test CPU"}}`)})
	case remote.MethodNodeAssetsScan:
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: json.RawMessage(nodeAssetFixture)})
	case remote.MethodNodeModelRootsGet:
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: json.RawMessage(`{"primary_root":"/models","extra_roots":[]}`)})
	case remote.MethodNodeDownloadList, remote.MethodServiceList, remote.MethodJobList:
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: json.RawMessage(`{}`)})
	case remote.MethodNodeMigrateRuntime:
		n.handleMigrateRPC(frame, hooks)
	default:
		if frame.ID != "" {
			n.writeFrame(migTestWireFrame{ID: frame.ID, Result: json.RawMessage(`{}`)})
		}
	}
}

func (n *migTestV1Node) handleMigrateRPC(frame migTestWireFrame, hooks migV1Hooks) {
	var raw map[string]any
	_ = json.Unmarshal(frame.Params, &raw)
	action, _ := raw["action"].(string)
	migID, _ := raw["migration_id"].(string)
	n.mu.Lock()
	n.actions = append(n.actions, action)
	if action == "stage_and_probe" {
		n.stageParams = raw
	}
	if action == "rollback" {
		n.rollbacks = append(n.rollbacks, raw)
	}
	n.mu.Unlock()

	switch action {
	case "stage_and_probe":
		var running []string
		var rpcErr *remote.RPCError
		if hooks.onStage != nil {
			running, rpcErr = hooks.onStage(raw, migID)
		}
		if rpcErr != nil {
			n.writeFrame(migTestWireFrame{ID: frame.ID, Error: rpcErr})
			return
		}
		res, _ := json.Marshal(map[string]any{
			"migration_id": migID, "state": "candidate_started",
			"target_version": raw["target_version"], "running_service_ids": running,
		})
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: res})
	case "switch_autostart":
		mode := "systemd"
		var rpcErr *remote.RPCError
		if hooks.onSwitch != nil {
			mode, rpcErr = hooks.onSwitch(raw, migID)
		}
		if rpcErr != nil {
			n.writeFrame(migTestWireFrame{ID: frame.ID, Error: rpcErr})
			return
		}
		res, _ := json.Marshal(map[string]any{
			"migration_id": migID, "state": "autostart_switched",
			"autostart": map[string]any{"mode": mode, "installed": mode != "none"},
		})
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: res})
	case "rollback":
		res, _ := json.Marshal(map[string]any{"migration_id": migID, "state": "rolled_back"})
		n.writeFrame(migTestWireFrame{ID: frame.ID, Result: res})
	default:
		n.writeFrame(migTestWireFrame{ID: frame.ID, Error: &remote.RPCError{Code: "invalid_request", Message: "bad action"}})
	}
}

func startMigV2Candidate(t *testing.T, hubAddr string, tlsCfg *tls.Config, hello remote.ControlV2Hello, echoAddr string) *migTestV2Candidate {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := remote.DialControlV2(ctx, hubAddr, tlsCfg)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	helloBytes, err := json.Marshal(hello)
	must(t, err)
	must(t, remote.WriteControlV2Frame(conn, remote.ControlV2Frame{
		Type: remote.ControlV2FrameHello, MigrationID: hello.MigrationID, Data: helloBytes,
	}))
	cand := &migTestV2Candidate{
		conn: conn, highTx: make(chan remote.ControlV2Frame, 64),
		acks: make(chan remote.ControlV2MigrationAck, 8), stopCh: make(chan struct{}), done: make(chan struct{}),
	}
	go func() {
		for {
			select {
			case <-cand.stopCh:
				return
			case f := <-cand.highTx:
				if remote.WriteControlV2Frame(cand.conn, f) != nil {
					cand.close()
					return
				}
			}
		}
	}()
	go func() {
		defer func() { cand.stopOnce.Do(func() { close(cand.stopCh) }); close(cand.done) }()
		reader := bufio.NewReader(conn)
		for {
			frame, err := remote.ReadControlV2Frame(reader)
			if err != nil {
				return
			}
			switch frame.Type {
			case remote.ControlV2FrameMigrationAck:
				select {
				case cand.acks <- frame.MigrationAck():
				default:
				}
			case remote.ControlV2FramePing:
				cand.send(remote.ControlV2Frame{Type: remote.ControlV2FramePong, RequestID: frame.RequestID, Data: frame.Data})
			case remote.ControlV2FrameOpenTunnel:
				if echoAddr != "" && frame.StreamID != "" {
					cand.tunnelCount.Add(1)
					go dialMigReverseTunnel(hubAddr, tlsCfg, frame.StreamID, echoAddr)
				}
			case remote.ControlV2FrameRPCReq:
				result := json.RawMessage(`{}`)
				if frame.Method == remote.MethodNodePing {
					result = json.RawMessage(`{"ok":true,"cli_version":"1.2.4"}`)
				}
				cand.send(remote.ControlV2Frame{
					Type: remote.ControlV2FrameRPCResp, RequestID: frame.RequestID,
					TerminalState: remote.RPCStateCompleted, Result: result,
				})
			}
		}
	}()
	return cand
}

func (c *migTestV2Candidate) send(f remote.ControlV2Frame) {
	select {
	case c.highTx <- f:
	case <-c.stopCh:
	}
}

func (c *migTestV2Candidate) close() {
	c.stopOnce.Do(func() { close(c.stopCh) })
	_ = c.conn.Close()
}

func newRealMigrationEnv(t *testing.T, hooks migV1Hooks) *migTestEnv {
	t.Helper()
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

	echoAddr, echoPort := startMigEchoServer(t)
	nodeID, tlsCfg := pairRealTestNode(t, svc, hub, hooks.cliVersion)
	v1 := startMigV1Node(t, hub, tlsCfg, nodeID, echoAddr, hooks)
	waitForRemoteNodeState(t, svc, nodeID, func(s NodeSnapshot) bool { return s.Online })
	return &migTestEnv{
		svc: svc, hub: hub, migHub: hub.(remote.MigrationHub), nodeID: nodeID,
		tlsCfg: tlsCfg, echoAddr: echoAddr, echoPort: echoPort, v1: v1,
	}
}

func (e *migTestEnv) spawnV2Async(t *testing.T, migID, hostname string) <-chan *migTestV2Candidate {
	ch := make(chan *migTestV2Candidate, 1)
	go func() {
		ch <- startMigV2Candidate(t, e.hub.Addr(), e.tlsCfg, remote.ControlV2Hello{
			NodePeerInfo: remote.NodePeerInfo{
				NodeID: e.nodeID, Hostname: hostname, OS: "linux", Arch: "amd64",
				Platform: "linux/amd64", CLIVersion: "1.2.4",
			},
			ProtocolVersion: remote.ProtocolVersionV2,
			MigrationID:     migID,
		}, "")
	}()
	return ch
}
