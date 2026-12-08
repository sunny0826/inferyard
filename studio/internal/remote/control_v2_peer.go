package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	controlV2HighTxBuffer           = 256
	maxCoalescedProgressKeys        = 64
	maxControlV2RPCStateHistory     = 1024
	defaultProgressCoalesceInterval = 15 * time.Millisecond
)

var (
	_ controlPeer   = (*nodePeer)(nil)
	_ controlPeer   = (*controlV2Peer)(nil)
	_ ControlV2Peer = (*controlV2Peer)(nil)
)

type rpcCallEntry struct {
	respCh          chan rpcResponse
	done            chan struct{}
	state           RPCTerminalState
	cancelRequested bool
}

type controlV2Peer struct {
	hub         *hub
	nodeID      string
	migrationID string
	conn        *tls.Conn
	reader      *bufio.Reader

	active atomic.Bool

	highTx     chan ControlV2Frame
	lowTxMu    sync.Mutex
	lowTxQueue map[string]ControlV2Frame
	lowTxOrder []string
	lowNotify  chan struct{}

	inProgressMu     sync.Mutex
	inProgress       map[string]ControlV2Frame
	inProgressNotify chan struct{}
	coalesceInterval time.Duration

	pendingMu     sync.Mutex
	rpcCalls      map[string]*rpcCallEntry
	rpcStates     map[string]RPCTerminalState
	rpcStateOrder []string
	pendingPings  map[string]chan struct{}

	infoMu sync.RWMutex
	info   NodePeerInfo

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	receivedProgress  atomic.Uint64
	deliveredProgress atomic.Uint64
	coalescedProgress atomic.Uint64
	droppedProgress   atomic.Uint64
	highTxSent        atomic.Uint64
	lowTxCoalesced    atomic.Uint64
}

func newControlV2Peer(h *hub, attach controlV2Attach) *controlV2Peer {
	return &controlV2Peer{
		hub:              h,
		nodeID:           attach.nodeID,
		migrationID:      attach.migrationID,
		conn:             attach.conn,
		reader:           attach.reader,
		highTx:           make(chan ControlV2Frame, controlV2HighTxBuffer),
		lowTxQueue:       make(map[string]ControlV2Frame),
		lowNotify:        make(chan struct{}, 1),
		inProgress:       make(map[string]ControlV2Frame),
		inProgressNotify: make(chan struct{}, 1),
		coalesceInterval: defaultProgressCoalesceInterval,
		rpcCalls:         make(map[string]*rpcCallEntry),
		rpcStates:        make(map[string]RPCTerminalState),
		pendingPings:     make(map[string]chan struct{}),
		info:             attach.info,
		done:             make(chan struct{}),
	}
}

func (p *controlV2Peer) NodeID() string { return p.nodeID }

func (p *controlV2Peer) ProtocolVersion() int { return ProtocolVersionV2 }

func (p *controlV2Peer) isActive() bool { return p.active.Load() }

func (p *controlV2Peer) promoteActive() { p.active.Store(true) }

func (p *controlV2Peer) Info() NodePeerInfo {
	p.infoMu.RLock()
	defer p.infoMu.RUnlock()
	info := p.info
	if p.info.DeviceSnapshot != nil {
		info.DeviceSnapshot = append(json.RawMessage(nil), p.info.DeviceSnapshot...)
	}
	return info
}

func (p *controlV2Peer) Connected() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *controlV2Peer) Stats() ControlV2Stats {
	return ControlV2Stats{
		ReceivedProgress:  p.receivedProgress.Load(),
		DeliveredProgress: p.deliveredProgress.Load(),
		CoalescedProgress: p.coalescedProgress.Load(),
		DroppedProgress:   p.droppedProgress.Load(),
		HighTxSent:        p.highTxSent.Load(),
		LowTxCoalesced:    p.lowTxCoalesced.Load(),
	}
}

func (p *controlV2Peer) Call(ctx context.Context, method string, params any, result any) error {
	requestID, err := randomID("rpc2-")
	if err != nil {
		return err
	}
	return p.CallWithID(ctx, requestID, method, params, result)
}

func (p *controlV2Peer) CallWithID(ctx context.Context, requestID, method string, params any, result any) error {
	ctx, err := validateCallInputs(ctx, requestID, method)
	if err != nil {
		return err
	}
	rawParams, err := marshalRPCParams(params)
	if err != nil {
		return err
	}
	entry, err := p.registerRPCCall(requestID)
	if err != nil {
		return err
	}
	err = p.enqueueHigh(ctx, ControlV2Frame{
		Type:      ControlV2FrameRPCReq,
		RequestID: requestID,
		Method:    method,
		Params:    rawParams,
	})
	if err != nil {
		p.finishRPCCall(requestID, RPCStateFailed, rpcResponse{})
		return err
	}
	return p.awaitRPCResponse(ctx, requestID, entry, result)
}

func validateCallInputs(ctx context.Context, requestID, method string) (context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if requestID == "" {
		return nil, fmt.Errorf("RPC request ID is required")
	}
	if method == "" {
		return nil, fmt.Errorf("RPC method is required")
	}
	return ctx, nil
}

func (p *controlV2Peer) registerRPCCall(requestID string) (*rpcCallEntry, error) {
	if !p.Connected() {
		return nil, ErrPeerOffline
	}
	entry := &rpcCallEntry{
		respCh: make(chan rpcResponse, 1),
		done:   make(chan struct{}),
		state:  RPCStateRunning,
	}
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if !p.Connected() {
		return nil, ErrPeerOffline
	}
	if _, exists := p.rpcCalls[requestID]; exists {
		return nil, ErrDuplicateRequestID
	}
	if _, exists := p.rpcStates[requestID]; exists {
		return nil, ErrDuplicateRequestID
	}
	p.rpcCalls[requestID] = entry
	return entry, nil
}

func (p *controlV2Peer) awaitRPCResponse(ctx context.Context, requestID string, entry *rpcCallEntry, result any) error {
	select {
	case <-ctx.Done():
		p.markCallCancelledOnContext(requestID, entry, ctx.Err().Error())
		return ctx.Err()
	case <-p.done:
		return ErrPeerOffline
	case response := <-entry.respCh:
		return decodeRPCResponse(response, result)
	}
}

func (p *controlV2Peer) markCallCancelledOnContext(requestID string, entry *rpcCallEntry, reason string) {
	p.pendingMu.Lock()
	if cur, ok := p.rpcCalls[requestID]; ok && cur == entry {
		cur.cancelRequested = true
		cur.respCh = nil
	}
	p.pendingMu.Unlock()
	p.tryEnqueueHigh(ControlV2Frame{
		Type:      ControlV2FrameRPCCancel,
		RequestID: requestID,
		Reason:    reason,
	})
}

func (p *controlV2Peer) Cancel(ctx context.Context, requestID string) (RPCTerminalState, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), peerWriteTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	entry, terminal, found := p.beginCancelLookup(requestID)
	if !found {
		return "", ErrRPCNotFound
	}
	if entry == nil {
		return terminal, nil
	}
	if err := p.enqueueHigh(ctx, ControlV2Frame{
		Type:      ControlV2FrameRPCCancel,
		RequestID: requestID,
		Reason:    "cancelled",
	}); err != nil {
		return "", err
	}
	return p.awaitCancelTerminal(ctx, requestID, entry)
}

func (p *controlV2Peer) beginCancelLookup(requestID string) (*rpcCallEntry, RPCTerminalState, bool) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if entry := p.rpcCalls[requestID]; entry != nil {
		entry.cancelRequested = true
		return entry, "", true
	}
	if state, ok := p.rpcStates[requestID]; ok {
		return nil, state, true
	}
	return nil, "", false
}

func (p *controlV2Peer) awaitCancelTerminal(ctx context.Context, requestID string, entry *rpcCallEntry) (RPCTerminalState, error) {
	select {
	case <-entry.done:
		return p.terminalStateAfterDone(requestID, entry), nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-p.done:
		if state, ok := p.RequestState(requestID); ok {
			return state, nil
		}
		return RPCStateCancelled, nil
	}
}

func (p *controlV2Peer) terminalStateAfterDone(requestID string, entry *rpcCallEntry) RPCTerminalState {
	if state, ok := p.RequestState(requestID); ok {
		return state
	}
	p.pendingMu.Lock()
	state := entry.state
	p.pendingMu.Unlock()
	return state
}

func (p *controlV2Peer) RequestState(requestID string) (RPCTerminalState, bool) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if entry, ok := p.rpcCalls[requestID]; ok {
		return entry.state, true
	}
	if state, ok := p.rpcStates[requestID]; ok {
		return state, true
	}
	return "", false
}

func (p *controlV2Peer) Ping(ctx context.Context) (time.Duration, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), peerWriteTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	pingID, ch, err := p.registerPing()
	if err != nil {
		return 0, err
	}
	defer p.unregisterPing(pingID)
	started := time.Now()
	if err := p.enqueueHigh(ctx, ControlV2Frame{Type: ControlV2FramePing, RequestID: pingID}); err != nil {
		return 0, err
	}
	select {
	case <-ch:
		return time.Since(started), nil
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-p.done:
		return 0, ErrPeerOffline
	}
}

func (p *controlV2Peer) registerPing() (string, chan struct{}, error) {
	if !p.Connected() {
		return "", nil, ErrPeerOffline
	}
	pingID, err := randomID("ping-")
	if err != nil {
		return "", nil, err
	}
	ch := make(chan struct{}, 1)
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if !p.Connected() {
		return "", nil, ErrPeerOffline
	}
	p.pendingPings[pingID] = ch
	return pingID, ch, nil
}

func (p *controlV2Peer) unregisterPing(pingID string) {
	p.pendingMu.Lock()
	delete(p.pendingPings, pingID)
	p.pendingMu.Unlock()
}

func (p *controlV2Peer) openTunnel(streamID string, targetPort int, serviceID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), peerWriteTimeout)
	defer cancel()
	return p.enqueueHigh(ctx, ControlV2Frame{
		Type:       ControlV2FrameOpenTunnel,
		StreamID:   streamID,
		TargetPort: targetPort,
		ServiceID:  serviceID,
	})
}

func (p *controlV2Peer) sendEvent(event string, data json.RawMessage, coalesceKey string) error {
	frame := ControlV2Frame{
		Type:        ControlV2FrameEvent,
		Event:       event,
		Data:        data,
		CoalesceKey: coalesceKey,
	}
	if isControlV2ProgressFrame(frame) {
		p.enqueueLowOutbound(controlV2ProgressKey(frame), frame)
		return nil
	}
	return p.enqueueHigh(nil, frame)
}

func (p *controlV2Peer) Close() error {
	err := p.conn.Close()
	p.shutdown("closed")
	return err
}

func (p *controlV2Peer) handleRPCResp(frame ControlV2Frame) {
	if frame.RequestID == "" {
		return
	}
	state := resolveRPCTerminalState(frame)
	p.finishRPCCall(frame.RequestID, state, rpcResponse{result: frame.Result, err: frame.Error})
}

func resolveRPCTerminalState(frame ControlV2Frame) RPCTerminalState {
	if frame.TerminalState != "" {
		return frame.TerminalState
	}
	if frame.Error != nil && frame.Error.Code == "cancelled" {
		return RPCStateCancelled
	}
	if frame.Error != nil {
		return RPCStateFailed
	}
	return RPCStateCompleted
}

func (p *controlV2Peer) finishRPCCall(requestID string, state RPCTerminalState, resp rpcResponse) {
	p.pendingMu.Lock()
	entry := p.rpcCalls[requestID]
	if entry == nil {
		p.pendingMu.Unlock()
		return
	}
	delete(p.rpcCalls, requestID)
	entry.state = state
	p.recordRPCStateLocked(requestID, state)
	respCh := entry.respCh
	close(entry.done)
	p.pendingMu.Unlock()
	if respCh != nil {
		select {
		case respCh <- resp:
		default:
		}
	}
}

func (p *controlV2Peer) recordRPCStateLocked(requestID string, state RPCTerminalState) {
	if _, exists := p.rpcStates[requestID]; !exists {
		if len(p.rpcStateOrder) >= maxControlV2RPCStateHistory {
			evict := p.rpcStateOrder[0]
			p.rpcStateOrder = p.rpcStateOrder[1:]
			delete(p.rpcStates, evict)
		}
		p.rpcStateOrder = append(p.rpcStateOrder, requestID)
	}
	p.rpcStates[requestID] = state
}

func (p *controlV2Peer) handlePong(frame ControlV2Frame) {
	if frame.RequestID == "" {
		return
	}
	p.pendingMu.Lock()
	ch := p.pendingPings[frame.RequestID]
	delete(p.pendingPings, frame.RequestID)
	p.pendingMu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
