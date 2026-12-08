package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

type controlV2Attach struct {
	nodeID      string
	migrationID string
	conn        *tls.Conn
	reader      *bufio.Reader
	peerCerts   []*x509.Certificate
	info        NodePeerInfo
	hello       ControlV2Hello
}

// EncodeControlV2Frame serializes a ControlV2Frame into a 4-byte big-endian
// length-prefixed JSON payload bounded by MaxControlLineBytes.
func EncodeControlV2Frame(frame ControlV2Frame) ([]byte, error) {
	if frame.Type == "" {
		return nil, fmt.Errorf("control v2 frame type is required")
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 || len(payload) > MaxControlLineBytes {
		return nil, fmt.Errorf("control v2 frame payload size %d out of bounds", len(payload))
	}
	buf := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(payload)))
	copy(buf[4:], payload)
	return buf, nil
}

// DecodeControlV2Frame unmarshals a single ControlV2Frame JSON payload.
func DecodeControlV2Frame(payload []byte) (ControlV2Frame, error) {
	if len(payload) == 0 || len(payload) > MaxControlLineBytes {
		return ControlV2Frame{}, fmt.Errorf("control v2 frame payload size %d out of bounds", len(payload))
	}
	var frame ControlV2Frame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return ControlV2Frame{}, err
	}
	if frame.Type == "" {
		return ControlV2Frame{}, fmt.Errorf("control v2 frame missing type")
	}
	return frame, nil
}

// ReadControlV2Frame reads one 4-byte length-prefixed ControlV2Frame from reader.
func ReadControlV2Frame(reader io.Reader) (ControlV2Frame, error) {
	if reader == nil {
		return ControlV2Frame{}, fmt.Errorf("control v2 reader is nil")
	}
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return ControlV2Frame{}, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || int(length) > MaxControlLineBytes {
		return ControlV2Frame{}, fmt.Errorf("control v2 frame length %d exceeds limit %d", length, MaxControlLineBytes)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return ControlV2Frame{}, err
	}
	return DecodeControlV2Frame(payload)
}

// WriteControlV2Frame writes one 4-byte length-prefixed ControlV2Frame to w.
func WriteControlV2Frame(w io.Writer, frame ControlV2Frame) error {
	if w == nil {
		return fmt.Errorf("control v2 writer is nil")
	}
	buf, err := EncodeControlV2Frame(frame)
	if err != nil {
		return err
	}
	_, err = w.Write(buf)
	return err
}

func isControlV2ProgressFrame(frame ControlV2Frame) bool {
	if frame.Type != ControlV2FrameEvent {
		return false
	}
	return frame.Event == EventJobProgress ||
		frame.CoalesceKey != "" ||
		strings.EqualFold(frame.Priority, "low")
}

func controlV2ProgressKey(frame ControlV2Frame) string {
	if frame.CoalesceKey != "" {
		return frame.CoalesceKey
	}
	if key := progressKeyFromData(frame.Event, frame.Data); key != "" {
		return key
	}
	if frame.Event != "" {
		return frame.Event
	}
	return "progress"
}

func progressKeyFromData(event string, data json.RawMessage) string {
	if len(data) == 0 {
		return ""
	}
	var meta struct {
		JobID      string `json:"job_id"`
		DownloadID string `json:"download_id"`
		ServiceID  string `json:"service_id"`
	}
	if json.Unmarshal(data, &meta) != nil {
		return ""
	}
	switch {
	case meta.JobID != "":
		return event + ":job:" + meta.JobID
	case meta.DownloadID != "":
		return event + ":dl:" + meta.DownloadID
	case meta.ServiceID != "":
		return event + ":svc:" + meta.ServiceID
	default:
		return ""
	}
}

func validMigrationID(migrationID string) bool {
	return validStreamID(migrationID)
}

func (h *hub) handleControlV2(conn *tls.Conn, reader *bufio.Reader) {
	nodeID, err := h.authenticatedNode(conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	peerCerts := slices.Clone(conn.ConnectionState().PeerCertificates)
	hello, ok := readControlV2Hello(reader)
	if !ok {
		_ = conn.Close()
		return
	}
	if hello.VerifyOnly {
		h.handleVerifyControlV2(conn, reader)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	attach := buildControlV2Attach(nodeID, conn, reader, peerCerts, hello)
	if attach.migrationID == "" {
		h.attachDirectControlV2(attach)
		return
	}
	h.attachCandidateControlV2(attach)
}

func readControlV2Hello(reader *bufio.Reader) (ControlV2Hello, bool) {
	frame, err := ReadControlV2Frame(reader)
	if err != nil || frame.Type != ControlV2FrameHello {
		return ControlV2Hello{}, false
	}
	var hello ControlV2Hello
	if len(frame.Data) > 0 {
		if err := json.Unmarshal(frame.Data, &hello); err != nil {
			return ControlV2Hello{}, false
		}
	}
	if hello.MigrationID == "" && frame.MigrationID != "" {
		hello.MigrationID = frame.MigrationID
	}
	return hello, true
}

func buildControlV2Attach(nodeID string, conn *tls.Conn, reader *bufio.Reader, peerCerts []*x509.Certificate, hello ControlV2Hello) controlV2Attach {
	info := hello.NodePeerInfo
	info.NodeID = nodeID
	info.RemoteAddr = conn.RemoteAddr().String()
	if info.Transport == "" {
		info.Transport = "mtls"
	}
	now := time.Now()
	info.ConnectedAt = now
	info.LastHeartbeatAt = now
	return controlV2Attach{
		nodeID:      nodeID,
		migrationID: hello.MigrationID,
		conn:        conn,
		reader:      reader,
		peerCerts:   peerCerts,
		info:        info,
		hello:       hello,
	}
}

func (h *hub) handleVerifyControlV2(conn *tls.Conn, reader *bufio.Reader) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(peerWriteTimeout))
	frame, err := ReadControlV2Frame(reader)
	if err != nil || frame.Type != ControlV2FramePing {
		return
	}
	_ = WriteControlV2Frame(conn, ControlV2Frame{
		Type:      ControlV2FramePong,
		RequestID: frame.RequestID,
		Data:      frame.Data,
	})
}

func (h *hub) attachDirectControlV2(attach controlV2Attach) {
	peer := newControlV2Peer(h, attach)
	peer.promoteActive()
	previous, installed := h.installDirectControlV2Peer(attach.nodeID, attach.peerCerts, peer)
	if !installed {
		_ = attach.conn.Close()
		return
	}
	if previous != nil {
		notifyAndCloseSupersededPeer(previous)
	}
	peer.run()
}

const supersededFlushTimeout = 250 * time.Millisecond

func notifyAndCloseSupersededPeer(previous controlPeer) {
	prevV2, ok := previous.(*controlV2Peer)
	if !ok {
		_ = previous.Close()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), supersededFlushTimeout)
	defer cancel()
	err := prevV2.enqueueHigh(ctx, ControlV2Frame{
		Type:   ControlV2FrameEvent,
		Event:  EventPeerSuperseded,
		Reason: "superseded",
	})
	if err == nil {
		timer := time.NewTimer(supersededFlushTimeout)
		select {
		case <-prevV2.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	_ = prevV2.Close()
}

func (h *hub) installDirectControlV2Peer(nodeID string, peerCerts []*x509.Certificate, peer *controlV2Peer) (controlPeer, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	if verifiedID, err := h.ca.verifyPeer(peerCerts); err != nil || verifiedID != nodeID {
		return nil, false
	}
	if h.v2Fenced == nil {
		h.v2Fenced = make(map[string]struct{})
	}
	h.v2Fenced[nodeID] = struct{}{}
	previous := h.peers[nodeID]
	h.peers[nodeID] = peer
	peerInfo := peer.Info()
	h.events.emit(HubEvent{Type: HubEventPeerConnected, NodeID: nodeID, Peer: &peerInfo})
	return previous, true
}
