package remote

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// DialControlV2 connects to a Hub over TLS 1.3 and writes the INFERYARD_CONTROL 2
// handshake line, returning a ready-to-frame TLS connection.
func DialControlV2(ctx context.Context, addr string, tlsCfg *tls.Config) (*tls.Conn, error) {
	conn, err := dialHubTLS(ctx, addr, tlsCfg)
	if err != nil {
		return nil, err
	}
	if err := writeHandshakeLine(ctx, conn, HandshakeControlV2Prefix+"\n"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// DialTunnelV1 connects to a Hub over TLS 1.3 and writes the INFERYARD_TUNNEL 1
// handshake line for streamID, returning a raw bidirectional stream connection.
func DialTunnelV1(ctx context.Context, addr string, tlsCfg *tls.Config, streamID string) (*tls.Conn, error) {
	if !validStreamID(streamID) {
		return nil, fmt.Errorf("invalid tunnel stream ID")
	}
	conn, err := dialHubTLS(ctx, addr, tlsCfg)
	if err != nil {
		return nil, err
	}
	if err := writeHandshakeLine(ctx, conn, HandshakeTunnelPrefix+streamID+"\n"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func dialHubTLS(ctx context.Context, addr string, tlsCfg *tls.Config) (*tls.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(addr) == "" {
		return nil, ErrInvalidNodeEndpoint
	}
	if tlsCfg == nil {
		return nil, fmt.Errorf("TLS config is required")
	}
	cfg := tlsCfg.Clone()
	if cfg.MinVersion < tls.VersionTLS13 {
		cfg.MinVersion = tls.VersionTLS13
	}
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: peerWriteTimeout},
		Config:    cfg,
	}
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	tlsConn, ok := rawConn.(*tls.Conn)
	if !ok {
		_ = rawConn.Close()
		return nil, fmt.Errorf("expected TLS connection, got %T", rawConn)
	}
	return tlsConn, nil
}

func writeHandshakeLine(ctx context.Context, conn *tls.Conn, line string) error {
	deadline := time.Now().Add(peerWriteTimeout)
	if ctx != nil {
		if ctxDeadline, ok := ctx.Deadline(); ok {
			deadline = ctxDeadline
		}
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if _, err := io.WriteString(conn, line); err != nil {
		return err
	}
	return conn.SetWriteDeadline(time.Time{})
}
