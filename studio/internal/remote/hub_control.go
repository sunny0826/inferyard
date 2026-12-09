package remote

import "slices"

func (h *hub) removePeer(peer *controlV2Peer, reason string) {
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
	if !ok || peer == nil || !peer.Connected() {
		return nil, false
	}
	return peer, true
}

func (h *hub) RevokeNode(nodeID string) error {
	if err := h.ca.revoke(nodeID); err != nil {
		return err
	}
	h.mu.Lock()
	peer := h.peers[nodeID]
	tunnels := h.detachTunnelsForNodeLocked(nodeID)
	pending := h.detachPendingStreamsForNodeLocked(nodeID)
	h.mu.Unlock()
	for _, stream := range pending {
		stream.close()
	}
	for _, tunnel := range tunnels {
		_ = tunnel.close()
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
