package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNodeStoreHasNoSecretsAndFiltersCorruption(t *testing.T) {
	hub := newMockRemoteHub()
	hub.paired = remote.PairedNodeCredentials{
		NodeID: "node-a", DisplayName: "Node A", Hostname: "host-a", Platform: "linux/amd64",
		PairedAt: time.Now().UTC(), CertFingerprint: "fingerprint-only",
	}
	hub.sshSession = remote.SSHSession{NodeID: "node-ssh", Host: "example.test", User: "gpu", ConnectedAt: time.Now().UTC()}
	svc, _ := newNodeTestService(t, hub)
	if _, apiErr := svc.DecideNodePairing(remote.PairingDecision{RequestID: "req", Option: remote.PairingApprove}); apiErr != nil {
		t.Fatal(apiErr)
	}
	_, apiErr := svc.ConnectSSHNode(context.Background(), remote.SSHConnectRequest{
		Command: "ssh -i /tmp/private-key gpu@example.test", Password: "super-secret-password",
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	path := filepath.Join(filepath.Dir(svc.settingsPath), "nodes.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{"super-secret-password", "private-key", "ssh -i"} {
		if strings.Contains(text, secret) {
			t.Fatalf("nodes.json contains secret %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, "ssh gpu@example.test") {
		t.Fatalf("safe SSH target missing: %s", text)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("nodes.json mode = %v, err=%v", info.Mode(), err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"nodes":[{"node_id":"../bad","transport":"mtls"},{"node_id":"node-ok","transport":"mtls"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	records, name, err := loadNodeStore(path)
	if err != nil || name != "" || len(records) != 1 || records["node-ok"].NodeID != "node-ok" {
		t.Fatalf("corrupt records were not filtered: records=%+v err=%v", records, err)
	}
	if err := os.WriteFile(path, []byte(`not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if records, _, err := loadNodeStore(path); err != nil || len(records) != 0 {
		t.Fatalf("malformed store must not fail startup: records=%+v err=%v", records, err)
	}
}

func TestNodeOperationsIgnoreActiveViewAndPreserveOpaquePath(t *testing.T) {
	hub := newMockRemoteHub()
	peerA, peerB := newMockNodePeer("node-a", "windows/amd64"), newMockNodePeer("node-b", "windows/amd64")
	hub.peers[peerA.info.NodeID], hub.peers[peerB.info.NodeID] = peerA, peerB
	for _, peer := range []*mockNodePeer{peerA, peerB} {
		peer.responses[remote.MethodServiceStart] = map[string]any{"service": map[string]any{"service_id": "same-service", "state": "running"}}
		peer.responses[remote.MethodServiceStop] = map[string]any{"service": map[string]any{"service_id": "same-service", "state": "stopping"}}
	}
	svc, _ := newNodeTestService(t, hub)
	req := NodeServiceStartRequest{Model: `C:\Models\Qwen3.gguf`, Engine: "llama.cpp", ContextSize: 4096}
	if _, apiErr := svc.StartNodeService(context.Background(), "node-a", req); apiErr != nil {
		t.Fatal(apiErr)
	}
	if apiErr := svc.SetActiveViewNodeID("node-b"); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := svc.StartNodeService(context.Background(), "node-b", req); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := svc.StopNodeService(context.Background(), "node-a", "same-service"); apiErr != nil {
		t.Fatal(apiErr)
	}
	if len(peerA.methodCalls(remote.MethodServiceStop)) != 1 || len(peerB.methodCalls(remote.MethodServiceStop)) != 0 {
		t.Fatalf("stop routed by active view: A=%+v B=%+v", peerA.calls, peerB.calls)
	}
	starts := peerA.methodCalls(remote.MethodServiceStart)
	var params map[string]any
	if json.Unmarshal(starts[0].Params, &params) != nil || params["model"] != req.Model {
		t.Fatalf("opaque Windows path changed: %s", starts[0].Params)
	}
	stateA, _ := svc.Node("node-a")
	stateB, _ := svc.Node("node-b")
	if len(stateA.Services) != 1 || len(stateB.Services) != 1 || stateA.Services[0].State != "stopping" || stateB.Services[0].State != "running" {
		t.Fatalf("same-name services not isolated: A=%+v B=%+v", stateA.Services, stateB.Services)
	}

	peerB.mu.Lock()
	beforeCalls := len(peerB.calls)
	peerB.mu.Unlock()
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	peerB.mu.Lock()
	afterCalls, closeCount := len(peerB.calls), peerB.closeCount
	peerB.mu.Unlock()
	if hub.closeCount != 1 || afterCalls != beforeCalls || closeCount != 0 {
		t.Fatalf("shutdown touched remote workloads: hub closes=%d extra calls=%d peer closes=%d", hub.closeCount, afterCalls-beforeCalls, closeCount)
	}
}
