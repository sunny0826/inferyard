package remote

import (
	"context"
	"encoding/json"
	"time"
)

func (p *controlV2Peer) enqueueHigh(ctx context.Context, frame ControlV2Frame) error {
	if !p.Connected() {
		return ErrPeerOffline
	}
	if ctx == nil {
		return p.enqueueHighWithTimeout(frame)
	}
	select {
	case p.highTx <- frame:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return ErrPeerOffline
	}
}

func (p *controlV2Peer) enqueueHighWithTimeout(frame ControlV2Frame) error {
	timer := time.NewTimer(peerWriteTimeout)
	defer timer.Stop()
	select {
	case p.highTx <- frame:
		return nil
	case <-p.done:
		return ErrPeerOffline
	case <-timer.C:
		return context.DeadlineExceeded
	}
}

func (p *controlV2Peer) tryEnqueueHigh(frame ControlV2Frame) bool {
	if !p.Connected() {
		return false
	}
	select {
	case p.highTx <- frame:
		return true
	case <-p.done:
		return false
	default:
		return false
	}
}

func (p *controlV2Peer) enqueueLowOutbound(key string, frame ControlV2Frame) {
	if !p.Connected() {
		return
	}
	p.lowTxMu.Lock()
	p.putLowOutboundLocked(key, frame)
	p.lowTxMu.Unlock()
	select {
	case p.lowNotify <- struct{}{}:
	default:
	}
}

func (p *controlV2Peer) putLowOutboundLocked(key string, frame ControlV2Frame) {
	if _, exists := p.lowTxQueue[key]; exists {
		p.lowTxQueue[key] = frame
		p.lowTxCoalesced.Add(1)
		return
	}
	if len(p.lowTxQueue) >= maxCoalescedProgressKeys && len(p.lowTxOrder) > 0 {
		evict := p.lowTxOrder[0]
		p.lowTxOrder = p.lowTxOrder[1:]
		delete(p.lowTxQueue, evict)
		p.lowTxCoalesced.Add(1)
	}
	p.lowTxQueue[key] = frame
	p.lowTxOrder = append(p.lowTxOrder, key)
}

func (p *controlV2Peer) popLowOutbound() (ControlV2Frame, bool) {
	p.lowTxMu.Lock()
	defer p.lowTxMu.Unlock()
	for len(p.lowTxOrder) > 0 {
		key := p.lowTxOrder[0]
		p.lowTxOrder = p.lowTxOrder[1:]
		frame, ok := p.lowTxQueue[key]
		if !ok {
			continue
		}
		delete(p.lowTxQueue, key)
		if len(p.lowTxOrder) > 0 {
			p.signalLowNotify()
		}
		return frame, true
	}
	return ControlV2Frame{}, false
}

func (p *controlV2Peer) signalLowNotify() {
	select {
	case p.lowNotify <- struct{}{}:
	default:
	}
}

func (p *controlV2Peer) run() {
	p.wg.Add(3)
	go p.writeLoop()
	go p.heartbeatLoop()
	go p.progressDispatchLoop()
	p.readLoop()
	p.wg.Wait()
}

func (p *controlV2Peer) writeWire(frame ControlV2Frame) error {
	data, err := EncodeControlV2Frame(frame)
	if err != nil {
		return err
	}
	_ = p.conn.SetWriteDeadline(time.Now().Add(peerWriteTimeout))
	_, err = p.conn.Write(data)
	return err
}

func (p *controlV2Peer) writeLoop() {
	defer p.wg.Done()
	for p.writeNextFrame() {
	}
}

func (p *controlV2Peer) writeNextFrame() bool {
	select {
	case <-p.done:
		return false
	case frame := <-p.highTx:
		return p.writeHighFrame(frame)
	default:
	}
	select {
	case <-p.done:
		return false
	case frame := <-p.highTx:
		return p.writeHighFrame(frame)
	case <-p.lowNotify:
		return p.writeLowFrame()
	}
}

func (p *controlV2Peer) writeHighFrame(frame ControlV2Frame) bool {
	if err := p.writeWire(frame); err != nil {
		p.shutdown("write failed")
		return false
	}
	p.highTxSent.Add(1)
	return true
}

func (p *controlV2Peer) writeLowFrame() bool {
	frame, ok := p.popLowOutbound()
	if !ok {
		return true
	}
	if err := p.writeWire(frame); err != nil {
		p.shutdown("write failed")
		return false
	}
	return true
}

func (p *controlV2Peer) readLoop() {
	defer p.shutdown("connection closed")
	for {
		_ = p.conn.SetReadDeadline(time.Now().Add(peerReadTimeout))
		frame, err := ReadControlV2Frame(p.reader)
		if err != nil {
			return
		}
		p.touchHeartbeat()
		p.handleInboundFrame(frame)
	}
}

func (p *controlV2Peer) touchHeartbeat() {
	p.infoMu.Lock()
	p.info.LastHeartbeatAt = time.Now()
	p.infoMu.Unlock()
}

func (p *controlV2Peer) handleInboundFrame(frame ControlV2Frame) {
	switch frame.Type {
	case ControlV2FrameRPCResp:
		p.handleRPCResp(frame)
	case ControlV2FramePing:
		p.tryEnqueueHigh(ControlV2Frame{
			Type:      ControlV2FramePong,
			RequestID: frame.RequestID,
			Data:      frame.Data,
		})
	case ControlV2FramePong:
		p.handlePong(frame)
	case ControlV2FrameEvent:
		p.handleInboundEvent(frame)
	}
}

func (p *controlV2Peer) handleInboundEvent(frame ControlV2Frame) {
	if isControlV2ProgressFrame(frame) {
		p.enqueueInboundProgress(frame)
		return
	}
	if !p.isActive() || frame.Event == "" {
		return
	}
	payload := append(json.RawMessage(nil), frame.Data...)
	p.hub.events.emit(HubEvent{
		Type: HubEventPeerEvent, NodeID: p.nodeID, EventName: frame.Event, Payload: payload,
	})
}

func (p *controlV2Peer) enqueueInboundProgress(frame ControlV2Frame) {
	p.receivedProgress.Add(1)
	if !p.isActive() {
		p.droppedProgress.Add(1)
		return
	}
	key := controlV2ProgressKey(frame)
	p.inProgressMu.Lock()
	if _, exists := p.inProgress[key]; exists {
		p.inProgress[key] = frame
		p.coalescedProgress.Add(1)
	} else if len(p.inProgress) >= maxCoalescedProgressKeys {
		p.droppedProgress.Add(1)
	} else {
		p.inProgress[key] = frame
	}
	p.inProgressMu.Unlock()
	select {
	case p.inProgressNotify <- struct{}{}:
	default:
	}
}

func (p *controlV2Peer) drainInboundProgress() []ControlV2Frame {
	p.inProgressMu.Lock()
	defer p.inProgressMu.Unlock()
	if len(p.inProgress) == 0 {
		return nil
	}
	batch := make([]ControlV2Frame, 0, len(p.inProgress))
	for key, frame := range p.inProgress {
		batch = append(batch, frame)
		delete(p.inProgress, key)
	}
	return batch
}

func (p *controlV2Peer) flushInboundProgress() bool {
	batch := p.drainInboundProgress()
	if len(batch) == 0 {
		return false
	}
	if !p.isActive() {
		p.droppedProgress.Add(uint64(len(batch)))
		return true
	}
	for _, frame := range batch {
		payload := append(json.RawMessage(nil), frame.Data...)
		p.hub.events.emit(HubEvent{
			Type: HubEventPeerEvent, NodeID: p.nodeID, EventName: frame.Event, Payload: payload,
		})
		p.deliveredProgress.Add(1)
	}
	return true
}

func (p *controlV2Peer) progressDispatchLoop() {
	defer p.wg.Done()
	interval := p.progressCoalesceInterval()
	var (
		lastFlush time.Time
		timer     *time.Timer
		timerC    <-chan time.Time
	)
	defer func() { stopProgressTimer(timer) }()

	for {
		select {
		case <-p.done:
			return
		case <-p.inProgressNotify:
			if lastFlush.IsZero() || time.Since(lastFlush) >= interval {
				stopProgressTimer(timer)
				timer, timerC = nil, nil
				if p.flushInboundProgress() {
					lastFlush = time.Now()
				}
			} else if timer == nil {
				timer, timerC = startProgressTimer(interval - time.Since(lastFlush))
			}
		case <-timerC:
			timer, timerC = nil, nil
			if p.flushInboundProgress() {
				lastFlush = time.Now()
			}
		}
	}
}

func (p *controlV2Peer) progressCoalesceInterval() time.Duration {
	if p.coalesceInterval > 0 {
		return p.coalesceInterval
	}
	return defaultProgressCoalesceInterval
}

func startProgressTimer(remaining time.Duration) (*time.Timer, <-chan time.Time) {
	if remaining < time.Millisecond {
		remaining = time.Millisecond
	}
	timer := time.NewTimer(remaining)
	return timer, timer.C
}

func stopProgressTimer(timer *time.Timer) {
	if timer == nil {
		return
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func (p *controlV2Peer) heartbeatLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(peerHeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			if !p.tryEnqueueHigh(ControlV2Frame{Type: ControlV2FramePing}) {
				p.shutdown("heartbeat queue full")
				return
			}
		}
	}
}

func (p *controlV2Peer) shutdown(reason string) {
	p.closeOnce.Do(func() {
		close(p.done)
		_ = p.conn.Close()
		p.failInflightCallsOnShutdown()
		p.hub.handleControlV2Closed(p, p.migrationID, reason)
	})
}

func (p *controlV2Peer) failInflightCallsOnShutdown() {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for id, entry := range p.rpcCalls {
		terminal := RPCStateFailed
		if entry.cancelRequested {
			terminal = RPCStateCancelled
		}
		entry.state = terminal
		p.recordRPCStateLocked(id, terminal)
		close(entry.done)
		delete(p.rpcCalls, id)
	}
	p.pendingPings = make(map[string]chan struct{})
}
