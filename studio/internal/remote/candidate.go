package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"slices"
	"time"
)

const (
	defaultCandidateTimeout = 60 * time.Second
	minCandidateTimeout     = 10 * time.Millisecond
	maxCandidateTimeout     = 5 * time.Minute
	maxPendingCandidates    = 64
	maxMigrationResults     = 256
)

var _ MigrationHub = (*hub)(nil)

type candidatePeer struct {
	migrationID     string
	nodeID          string
	expectedOld     controlPeer
	peer            *controlV2Peer
	peerCerts       []*x509.Certificate
	adoptedServices []AdoptedServiceInfo
	createdAt       time.Time
	probed          bool
	timer           *time.Timer
}

func (h *hub) candidateTimeout(requestedMs int64) time.Duration {
	timeout := defaultCandidateTimeout
	if h.candidateTTL > 0 {
		timeout = h.candidateTTL
	}
	if requestedMs <= 0 {
		return timeout
	}
	req := time.Duration(requestedMs) * time.Millisecond
	if req < minCandidateTimeout {
		return minCandidateTimeout
	}
	if req > maxCandidateTimeout {
		return maxCandidateTimeout
	}
	return req
}

func (h *hub) rejectCandidateConn(conn *tls.Conn, migrationID, reason string) {
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = WriteControlV2Frame(conn, ControlV2MigrationAck{
		MigrationID: migrationID,
		State:       MigrationStateRejected,
		OK:          false,
		Reason:      reason,
	}.Frame())
	_ = conn.Close()
}

func (h *hub) attachCandidateControlV2(attach controlV2Attach) {
	if !validMigrationID(attach.migrationID) {
		h.rejectCandidateConn(attach.conn, attach.migrationID, "invalid_migration_id")
		return
	}
	peer := newControlV2Peer(h, attach)
	timeout := h.candidateTimeout(attach.hello.CandidateTimeoutMs)
	rejectReason, closed := h.registerCandidate(attach, peer, timeout)
	if closed {
		_ = attach.conn.Close()
		return
	}
	if rejectReason != "" {
		h.rejectCandidateConn(attach.conn, attach.migrationID, rejectReason)
		return
	}
	peer.run()
}

func (h *hub) registerCandidate(attach controlV2Attach, peer *controlV2Peer, timeout time.Duration) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return "", true
	}
	if reason := h.validateCandidateLocked(attach); reason != "" {
		return reason, false
	}
	candidate := &candidatePeer{
		migrationID:     attach.migrationID,
		nodeID:          attach.nodeID,
		expectedOld:     h.peers[attach.nodeID],
		peer:            peer,
		peerCerts:       attach.peerCerts,
		adoptedServices: slices.Clone(attach.hello.AdoptedServices),
		createdAt:       time.Now(),
	}
	if h.candidates == nil {
		h.candidates = make(map[string]*candidatePeer)
	}
	h.candidates[attach.migrationID] = candidate
	// Queue pending ack before unlocking so it is guaranteed first on the wire.
	peer.highTx <- ControlV2MigrationAck{
		MigrationID: attach.migrationID,
		State:       MigrationStatePending,
		OK:          true,
	}.Frame()
	candidate.timer = time.AfterFunc(timeout, func() {
		h.expireCandidate(attach.migrationID, candidate)
	})
	return "", false
}

func (h *hub) validateCandidateLocked(attach controlV2Attach) string {
	if verifiedID, err := h.ca.verifyPeer(attach.peerCerts); err != nil || verifiedID != attach.nodeID {
		return "unauthorized"
	}
	if _, exists := h.candidates[attach.migrationID]; exists {
		return ErrMigrationDuplicate.Error()
	}
	if _, exists := h.migrationResults[attach.migrationID]; exists {
		return ErrMigrationDuplicate.Error()
	}
	if len(h.candidates) >= maxPendingCandidates {
		return "candidate_capacity_reached"
	}
	expectedOld := h.peers[attach.nodeID]
	if expectedOld == nil || !expectedOld.Connected() {
		return ErrPeerOffline.Error()
	}
	return ""
}

func (h *hub) CandidateReady(ctx context.Context, migrationID string) (CandidateInfo, error) {
	h.mu.RLock()
	candidate := h.candidates[migrationID]
	if candidate == nil {
		h.mu.RUnlock()
		return CandidateInfo{}, ErrMigrationNotFound
	}
	peer := candidate.peer
	h.mu.RUnlock()

	if !peer.Connected() {
		return CandidateInfo{}, ErrPeerOffline
	}
	if _, err := peer.Ping(ctx); err != nil {
		return CandidateInfo{}, err
	}
	return h.markCandidateProbed(migrationID, candidate)
}

func (h *hub) markCandidateProbed(migrationID string, candidate *candidatePeer) (CandidateInfo, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cur := h.candidates[migrationID]
	if cur != candidate {
		return CandidateInfo{}, ErrMigrationNotActive
	}
	cur.probed = true
	return CandidateInfo{
		MigrationID:     cur.migrationID,
		NodeID:          cur.nodeID,
		Peer:            cur.peer.Info(),
		AdoptedServices: slices.Clone(cur.adoptedServices),
		Connected:       cur.peer.Connected(),
		Probed:          cur.probed,
		CreatedAt:       cur.createdAt,
	}, nil
}

type commitDecision struct {
	candidate *candidatePeer
	oldPeer   controlPeer
	rejectAck string
	err       error
}

func (h *hub) CommitMigration(migrationID string) error {
	decision := h.commitMigrationLocked(migrationID)
	if decision.err != nil {
		if decision.rejectAck != "" && decision.candidate != nil {
			closeCandidateWithAck(decision.candidate.peer, migrationID, MigrationStateRejected, decision.rejectAck)
		}
		return decision.err
	}
	if decision.candidate == nil {
		return nil
	}
	decision.candidate.peer.tryEnqueueHigh(ControlV2MigrationAck{
		MigrationID: migrationID,
		State:       MigrationStateCommitted,
		OK:          true,
	}.Frame())
	if decision.oldPeer != nil {
		_ = decision.oldPeer.Close()
	}
	return nil
}

func (h *hub) commitMigrationLocked(migrationID string) commitDecision {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return commitDecision{err: fmt.Errorf("remote hub is closed")}
	}
	candidate := h.candidates[migrationID]
	if candidate == nil {
		return commitDecision{err: h.missingCandidateCommitErrLocked(migrationID)}
	}
	if candidate.timer != nil {
		candidate.timer.Stop()
	}
	delete(h.candidates, migrationID)
	if failed := h.verifyCandidateCommitPreconditionsLocked(migrationID, candidate); failed.err != nil {
		return failed
	}
	oldPeer := candidate.expectedOld
	candidate.peer.promoteActive()
	if h.v2Fenced == nil {
		h.v2Fenced = make(map[string]struct{})
	}
	h.v2Fenced[candidate.nodeID] = struct{}{}
	h.peers[candidate.nodeID] = candidate.peer
	info := candidate.peer.Info()
	h.recordMigrationResultLocked(MigrationResult{
		MigrationID:     migrationID,
		NodeID:          candidate.nodeID,
		State:           MigrationStateCommitted,
		AdoptedServices: slices.Clone(candidate.adoptedServices),
		UpdatedAt:       time.Now(),
	})
	h.events.emit(HubEvent{Type: HubEventPeerConnected, NodeID: candidate.nodeID, Peer: &info})
	return commitDecision{candidate: candidate, oldPeer: oldPeer}
}

func (h *hub) missingCandidateCommitErrLocked(migrationID string) error {
	existing, ok := h.migrationResults[migrationID]
	if !ok {
		return ErrMigrationNotFound
	}
	if existing.State == MigrationStateCommitted {
		return nil
	}
	return ErrMigrationNotActive
}

func (h *hub) verifyCandidateCommitPreconditionsLocked(migrationID string, candidate *candidatePeer) commitDecision {
	if !candidate.peer.Connected() {
		h.recordMigrationResultLocked(MigrationResult{
			MigrationID: migrationID, NodeID: candidate.nodeID,
			State: MigrationStateFailed, Reason: "candidate_disconnected", UpdatedAt: time.Now(),
		})
		return commitDecision{err: ErrPeerOffline}
	}
	if verifiedID, err := h.ca.verifyPeer(candidate.peerCerts); err != nil || verifiedID != candidate.nodeID {
		h.recordMigrationResultLocked(MigrationResult{
			MigrationID: migrationID, NodeID: candidate.nodeID,
			State: MigrationStateRejected, Reason: "certificate_revoked_or_invalid", UpdatedAt: time.Now(),
		})
		return commitDecision{candidate: candidate, rejectAck: ErrUnauthorized.Error(), err: ErrUnauthorized}
	}
	if h.peers[candidate.nodeID] != candidate.expectedOld {
		h.recordMigrationResultLocked(MigrationResult{
			MigrationID: migrationID, NodeID: candidate.nodeID,
			State: MigrationStateRejected, Reason: ErrMigrationPeerMismatch.Error(), UpdatedAt: time.Now(),
		})
		return commitDecision{candidate: candidate, rejectAck: ErrMigrationPeerMismatch.Error(), err: ErrMigrationPeerMismatch}
	}
	return commitDecision{}
}

func (h *hub) AbortMigration(migrationID string) error {
	h.mu.Lock()
	candidate := h.candidates[migrationID]
	if candidate == nil {
		_, existed := h.migrationResults[migrationID]
		h.mu.Unlock()
		if existed {
			return ErrMigrationNotActive
		}
		return ErrMigrationNotFound
	}
	if candidate.timer != nil {
		candidate.timer.Stop()
	}
	delete(h.candidates, migrationID)
	h.recordMigrationResultLocked(MigrationResult{
		MigrationID: migrationID, NodeID: candidate.nodeID,
		State: MigrationStateAborted, Reason: "aborted", UpdatedAt: time.Now(),
	})
	h.mu.Unlock()

	closeCandidateWithAck(candidate.peer, migrationID, MigrationStateAborted, "aborted")
	return nil
}

func (h *hub) MigrationStatus(migrationID string) (MigrationResult, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if result, ok := h.migrationResults[migrationID]; ok {
		result.AdoptedServices = slices.Clone(result.AdoptedServices)
		return result, true
	}
	if candidate, ok := h.candidates[migrationID]; ok {
		return MigrationResult{
			MigrationID:     candidate.migrationID,
			NodeID:          candidate.nodeID,
			State:           MigrationStatePending,
			AdoptedServices: slices.Clone(candidate.adoptedServices),
			UpdatedAt:       candidate.createdAt,
		}, true
	}
	return MigrationResult{}, false
}

func (h *hub) RollbackNodeProtocol(nodeID string) error {
	if nodeID == "" {
		return fmt.Errorf("node ID is required")
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return fmt.Errorf("remote hub is closed")
	}
	delete(h.v2Fenced, nodeID)
	candidates := h.detachCandidatesForNodeLocked(nodeID, MigrationStateAborted, "protocol_rollback")
	var v2Peer controlPeer
	if active := h.peers[nodeID]; active != nil && active.ProtocolVersion() >= ProtocolVersionV2 {
		v2Peer = active
	}
	h.mu.Unlock()

	for _, candidate := range candidates {
		closeCandidateWithAck(candidate.peer, candidate.migrationID, MigrationStateAborted, "protocol_rollback")
	}
	if v2Peer != nil {
		_ = v2Peer.Close()
	}
	return nil
}

func (h *hub) expireCandidate(migrationID string, candidate *candidatePeer) {
	h.mu.Lock()
	if h.candidates[migrationID] != candidate {
		h.mu.Unlock()
		return
	}
	delete(h.candidates, migrationID)
	h.recordMigrationResultLocked(MigrationResult{
		MigrationID: migrationID, NodeID: candidate.nodeID,
		State: MigrationStateTimedOut, Reason: "candidate_timeout", UpdatedAt: time.Now(),
	})
	h.mu.Unlock()

	closeCandidateWithAck(candidate.peer, migrationID, MigrationStateTimedOut, "candidate_timeout")
}

func closeCandidateWithAck(peer *controlV2Peer, migrationID string, state MigrationState, reason string) {
	peer.tryEnqueueHigh(ControlV2MigrationAck{
		MigrationID: migrationID,
		State:       state,
		OK:          false,
		Reason:      reason,
	}.Frame())
	_ = peer.Close()
}

func (h *hub) handleControlV2Closed(p *controlV2Peer, migrationID, reason string) {
	info := p.Info()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.peers[p.nodeID] == p {
		delete(h.peers, p.nodeID)
		h.events.emit(HubEvent{Type: HubEventPeerDisconnected, NodeID: p.nodeID, Peer: &info, Reason: reason})
		return
	}
	if migrationID == "" {
		return
	}
	candidate, ok := h.candidates[migrationID]
	if !ok || candidate.peer != p {
		return
	}
	if candidate.timer != nil {
		candidate.timer.Stop()
	}
	delete(h.candidates, migrationID)
	h.recordMigrationResultLocked(MigrationResult{
		MigrationID: migrationID, NodeID: p.nodeID,
		State: MigrationStateFailed, Reason: reason, UpdatedAt: time.Now(),
	})
}

func (h *hub) detachCandidatesForNodeLocked(nodeID string, state MigrationState, reason string) []*candidatePeer {
	detached := make([]*candidatePeer, 0)
	for id, candidate := range h.candidates {
		if candidate.nodeID != nodeID {
			continue
		}
		if candidate.timer != nil {
			candidate.timer.Stop()
		}
		delete(h.candidates, id)
		h.recordMigrationResultLocked(MigrationResult{
			MigrationID: id, NodeID: nodeID, State: state, Reason: reason, UpdatedAt: time.Now(),
		})
		detached = append(detached, candidate)
	}
	return detached
}

func (h *hub) recordMigrationResultLocked(res MigrationResult) {
	if h.migrationResults == nil {
		h.migrationResults = make(map[string]MigrationResult)
	}
	if _, exists := h.migrationResults[res.MigrationID]; !exists {
		if len(h.migrationOrder) >= maxMigrationResults {
			evict := h.migrationOrder[0]
			h.migrationOrder = h.migrationOrder[1:]
			delete(h.migrationResults, evict)
		}
		h.migrationOrder = append(h.migrationOrder, res.MigrationID)
	}
	h.migrationResults[res.MigrationID] = res
}
