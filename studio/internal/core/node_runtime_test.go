package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestManualDeviceRefreshCanFinishDuringConnectionSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hub := newMockRemoteHub()
	svc, _ := newNodeTestService(t, hub)
	peer := newMockNodePeer("node-a", "linux/amd64")
	entered, release := make(chan struct{}), make(chan struct{})
	var checks atomic.Int32
	peer.beforeCall = func(ctx context.Context, method string) error {
		if method != remote.MethodNodeDeviceCheck || checks.Add(1) != 1 {
			return nil
		}
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	hub.mu.Lock()
	hub.peers[peer.NodeID()] = peer
	hub.mu.Unlock()
	if _, err := svc.nodes.registerCredentials(remote.PairedNodeCredentials{NodeID: peer.NodeID()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan *ApiError, 1)
	go func() {
		_, err := svc.nodes.refreshNodeDevice(ctx, peer.NodeID(), false)
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("background check did not start")
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"new"}`))
	if _, err := svc.RefreshNodeDevice(ctx, peer.NodeID()); err != nil {
		t.Fatalf("manual device refresh failed: %v", err)
	}
	setNodeResponse(peer, remote.MethodNodeDeviceCheck, json.RawMessage(`{"gpu":"old"}`))
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	snapshot, _ := svc.Node(peer.NodeID())
	records, _, err := loadNodeStore(svc.nodes.storePath)
	if err != nil || !strings.Contains(string(snapshot.DeviceSnapshot.Snapshot), "new") ||
		!strings.Contains(string(records[peer.NodeID()].CachedDeviceSnapshot), "new") {
		t.Fatalf("older connection sync replaced newer device data: %+v, %v", snapshot.DeviceSnapshot, err)
	}
}

func waitForRemoteNodeState(t *testing.T, svc *Service, nodeID string, ready func(NodeSnapshot) bool) NodeSnapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, apiErr := svc.Node(nodeID)
		if apiErr == nil && ready(snapshot) {
			return snapshot
		}
		time.Sleep(10 * time.Millisecond)
	}
	snapshot, _ := svc.Node(nodeID)
	t.Fatalf("remote state was not synchronized: %+v", snapshot)
	return NodeSnapshot{}
}
