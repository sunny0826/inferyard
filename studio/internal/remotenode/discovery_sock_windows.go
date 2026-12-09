//go:build windows

package remotenode

import (
	"context"
	"net"
	"syscall"
	"unsafe"
)

const sioUDPConnReset uint32 = 0x9800000C

func openDiscoveryUDPSocket(ctx context.Context, bindIP string) (net.PacketConn, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, rawConn syscall.RawConn) error {
			var sockErr error
			if err := rawConn.Control(func(fd uintptr) {
				handle := syscall.Handle(fd)
				sockErr = syscall.SetsockoptInt(handle, syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
				var flag uint32
				var bytesReturned uint32
				_ = syscall.WSAIoctl(
					handle,
					sioUDPConnReset,
					(*byte)(unsafe.Pointer(&flag)),
					uint32(unsafe.Sizeof(flag)),
					nil,
					0,
					&bytesReturned,
					nil,
					0,
				)
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	return lc.ListenPacket(ctx, "udp4", net.JoinHostPort(bindIP, "0"))
}
