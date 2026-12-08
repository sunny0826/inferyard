package remote

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"slices"
	"time"
)

type controlPeer interface {
	NodePeer
	ProtocolVersion() int
	openTunnel(streamID string, targetPort int, serviceID string) error
}

func (h *hub) handleControl(conn *tls.Conn, reader *bufio.Reader) {
	nodeID, err := h.authenticatedNode(conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	peerCerts := slices.Clone(conn.ConnectionState().PeerCertificates)
	frame, err := decodeWireLine(reader)
	if err != nil || frame.Event != EventHello {
		_ = conn.Close()
		return
	}
	var helloMeta struct {
		VerifyOnly bool `json:"verify_only"`
	}
	if err := json.Unmarshal(frame.Data, &helloMeta); err != nil {
		_ = conn.Close()
		return
	}
	if helloMeta.VerifyOnly {
		h.handleVerifyControl(conn, reader)
		return
	}
	peer := h.buildV1Peer(nodeID, conn, reader, frame.Data)
	if peer == nil {
		_ = conn.Close()
		return
	}
	previous, installed := h.installV1Peer(nodeID, peerCerts, peer)
	if !installed {
		_ = conn.Close()
		return
	}
	if previous != nil {
		_ = previous.Close()
	}
	peer.readLoop()
}

func (h *hub) buildV1Peer(nodeID string, conn *tls.Conn, reader *bufio.Reader, helloData json.RawMessage) *nodePeer {
	peer := newNodePeer(h, nodeID, conn, reader)
	if err := json.Unmarshal(helloData, &peer.info); err != nil {
		return nil
	}
	_ = conn.SetDeadline(time.Time{})
	peer.info.NodeID = nodeID
	peer.info.RemoteAddr = conn.RemoteAddr().String()
	if peer.info.Transport == "" {
		peer.info.Transport = "mtls"
	}
	peer.info.ConnectedAt = time.Now()
	peer.info.LastHeartbeatAt = peer.info.ConnectedAt
	return peer
}

func (h *hub) installV1Peer(nodeID string, peerCerts []*x509.Certificate, peer *nodePeer) (controlPeer, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	if verifiedID, err := h.ca.verifyPeer(peerCerts); err != nil || verifiedID != nodeID {
		return nil, false
	}
	previous := h.peers[nodeID]
	if h.isV2FencedLocked(nodeID, previous) {
		return nil, false
	}
	h.peers[nodeID] = peer
	info := peer.Info()
	h.events.emit(HubEvent{Type: HubEventPeerConnected, NodeID: nodeID, Peer: &info})
	return previous, true
}

func (h *hub) isV2FencedLocked(nodeID string, active controlPeer) bool {
	if _, fenced := h.v2Fenced[nodeID]; fenced {
		return true
	}
	return active != nil && active.ProtocolVersion() >= ProtocolVersionV2
}

func (h *hub) handleVerifyControl(conn *tls.Conn, reader *bufio.Reader) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(peerWriteTimeout))
	frame, err := decodeWireLine(reader)
	if err != nil || frame.Event != EventPing {
		return
	}
	data, err := encodeWireFrame(wireFrame{Event: EventPong, Data: frame.Data})
	if err != nil {
		return
	}
	_, _ = conn.Write(data)
}

func (h *hub) removePeer(peer controlPeer, reason string) {
	info := peer.Info()
	nodeID := peer.NodeID()
	h.mu.Lock()
	if h.peers[nodeID] != peer {
		h.mu.Unlock()
		return
	}
	delete(h.peers, nodeID)
	h.events.emit(HubEvent{Type: HubEventPeerDisconnected, NodeID: nodeID, Peer: &info, Reason: reason})
	h.mu.Unlock()
}

func (h *hub) Peers() []NodePeer {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]string, 0, len(h.peers))
	for id := range h.peers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	peers := make([]NodePeer, 0, len(ids))
	for _, id := range ids {
		peers = append(peers, h.peers[id])
	}
	return peers
}

func (h *hub) Peer(nodeID string) (NodePeer, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	peer, ok := h.peers[nodeID]
	return peer, ok && peer.Connected()
}

func (h *hub) RevokeNode(nodeID string) error {
	if err := h.ca.revoke(nodeID); err != nil {
		return err
	}
	h.mu.Lock()
	peer := h.peers[nodeID]
	delete(h.v2Fenced, nodeID)
	candidates := h.detachCandidatesForNodeLocked(nodeID, MigrationStateAborted, "node_revoked")
	tunnels := h.detachTunnelsForNodeLocked(nodeID)
	pending := h.detachPendingStreamsForNodeLocked(nodeID)
	h.mu.Unlock()
	for _, stream := range pending {
		stream.close()
	}
	for _, tunnel := range tunnels {
		_ = tunnel.close()
	}
	for _, candidate := range candidates {
		_ = candidate.peer.Close()
	}
	if peer != nil {
		return peer.Close()
	}
	return nil
}

func (h *hub) detachTunnelsForNodeLocked(nodeID string) []*nodeTunnel {
	tunnels := make([]*nodeTunnel, 0)
	for id, tunnel := range h.tunnels {
		if tunnel.info.NodeID == nodeID {
			tunnels = append(tunnels, tunnel)
			delete(h.tunnels, id)
		}
	}
	return tunnels
}

func (h *hub) detachPendingStreamsForNodeLocked(nodeID string) []*pendingTunnelStream {
	pending := make([]*pendingTunnelStream, 0)
	for id, stream := range h.pendingStreams {
		if stream.nodeID == nodeID {
			pending = append(pending, stream)
			delete(h.pendingStreams, id)
		}
	}
	return pending
}
