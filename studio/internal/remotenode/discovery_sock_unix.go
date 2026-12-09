//go:build !windows

package remotenode

import (
	"context"
	"net"
	"syscall"
)

func openDiscoveryUDPSocket(ctx context.Context, bindIP string) (net.PacketConn, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, rawConn syscall.RawConn) error {
			var sockErr error
			if err := rawConn.Control(func(fd uintptr) {
				sockErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	return lc.ListenPacket(ctx, "udp4", net.JoinHostPort(bindIP, "0"))
}
