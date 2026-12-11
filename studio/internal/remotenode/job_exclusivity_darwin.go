//go:build darwin

package remotenode

import (
	"encoding/binary"
	"net/netip"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	darwinExProcPIDListFDs      int32  = 1
	darwinExProcPIDFDSocketInfo int32  = 3
	darwinExFDTypeSocket        uint32 = 2
	darwinExSockInfoTCP         int32  = 2
	darwinExTCPStateEstablished int32  = 4
	darwinExIniIPv4             uint8  = 0x1
	darwinExIniIPv6             uint8  = 0x2
	darwinExAFInet              int32  = 2
	darwinExAFInet6             int32  = 30
	darwinExFDInfoSize                 = 8
	darwinExSocketFDInfoSize    int32  = 792
	darwinExOffSOIFamily               = 184
	darwinExOffSOIKind                 = 256
	darwinExOffInsiFPort               = 264
	darwinExOffInsiLPort               = 268
	darwinExOffInsiVFlag               = 288
	darwinExOffInsiFAddr6              = 296
	darwinExOffInsiFAddr4              = 308
	darwinExOffTCPSIState              = 344
)

type darwinExFDInfo struct {
	FD     int32
	FDType uint32
}

type darwinExLibproc struct {
	pidinfo   func(pid int32, flavor int32, arg uint64, buf unsafe.Pointer, size int32) int32
	pidfdinfo func(pid int32, fd int32, flavor int32, buf unsafe.Pointer, size int32) int32
	errnoPtr  func() *int32
}

var loadDarwinExLibproc = sync.OnceValues(func() (darwinExLibproc, error) {
	procHandle, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinExLibproc{}, err
	}
	sysHandle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinExLibproc{}, err
	}
	var fn darwinExLibproc
	purego.RegisterLibFunc(&fn.pidinfo, procHandle, "proc_pidinfo")
	purego.RegisterLibFunc(&fn.pidfdinfo, procHandle, "proc_pidfdinfo")
	purego.RegisterLibFunc(&fn.errnoPtr, sysHandle, "__error")
	return fn, nil
})

func listProcessTreeEstablishedTCP(pids []int) ([]tcpEstablishedConn, error) {
	fn, err := loadDarwinExLibproc()
	if err != nil {
		return nil, err
	}
	var out []tcpEstablishedConn
	for _, pid := range pids {
		conns, pErr := darwinPIDEstablishedTCP(fn, pid)
		if pErr != nil {
			continue
		}
		out = append(out, conns...)
	}
	return out, nil
}

func darwinPIDEstablishedTCP(fn darwinExLibproc, pid int) ([]tcpEstablishedConn, error) {
	fds, err := darwinListPIDFDs(fn, int32(pid))
	if err != nil {
		return nil, err
	}
	var buf [darwinExSocketFDInfoSize]byte
	var out []tcpEstablishedConn
	for _, fd := range fds {
		if fd.FDType != darwinExFDTypeSocket {
			continue
		}
		n := darwinCallPIDFDInfo(fn, int32(pid), fd.FD, unsafe.Pointer(&buf[0]), darwinExSocketFDInfoSize)
		if n < darwinExSocketFDInfoSize {
			continue
		}
		if conn, ok := parseDarwinEstablishedTCPSocket(buf[:]); ok {
			out = append(out, conn)
		}
	}
	return out, nil
}

func darwinListPIDFDs(fn darwinExLibproc, pid int32) ([]darwinExFDInfo, error) {
	capBytes := darwinCallPIDInfo(fn, pid, darwinExProcPIDListFDs, nil, 0)
	if capBytes <= 0 {
		return nil, syscall.ESRCH
	}
	count := int(capBytes)/darwinExFDInfoSize + 16
	fds := make([]darwinExFDInfo, count)
	got := darwinCallPIDInfo(fn, pid, darwinExProcPIDListFDs, unsafe.Pointer(&fds[0]), int32(len(fds)*darwinExFDInfoSize))
	if got <= 0 {
		return nil, nil
	}
	return fds[:int(got)/darwinExFDInfoSize], nil
}

func darwinCallPIDInfo(fn darwinExLibproc, pid, flavor int32, buf unsafe.Pointer, size int32) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	*fn.errnoPtr() = 0
	return fn.pidinfo(pid, flavor, 0, buf, size)
}

func darwinCallPIDFDInfo(fn darwinExLibproc, pid, fd int32, buf unsafe.Pointer, size int32) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	*fn.errnoPtr() = 0
	return fn.pidfdinfo(pid, fd, darwinExProcPIDFDSocketInfo, buf, size)
}

func parseDarwinEstablishedTCPSocket(buf []byte) (tcpEstablishedConn, bool) {
	if len(buf) < int(darwinExSocketFDInfoSize) {
		return tcpEstablishedConn{}, false
	}
	if int32(binary.LittleEndian.Uint32(buf[darwinExOffSOIKind:darwinExOffSOIKind+4])) != darwinExSockInfoTCP {
		return tcpEstablishedConn{}, false
	}
	if int32(binary.LittleEndian.Uint32(buf[darwinExOffTCPSIState:darwinExOffTCPSIState+4])) != darwinExTCPStateEstablished {
		return tcpEstablishedConn{}, false
	}
	lport := int(binary.BigEndian.Uint16(buf[darwinExOffInsiLPort : darwinExOffInsiLPort+2]))
	fport := int(binary.BigEndian.Uint16(buf[darwinExOffInsiFPort : darwinExOffInsiFPort+2]))
	if lport < 1 || lport > 65535 || fport < 1 || fport > 65535 {
		return tcpEstablishedConn{}, false
	}
	remoteIP, ok := parseDarwinForeignAddr(buf)
	if !ok {
		return tcpEstablishedConn{}, false
	}
	return tcpEstablishedConn{localPort: lport, remoteIP: remoteIP, remotePort: fport}, true
}

func parseDarwinForeignAddr(buf []byte) (netip.Addr, bool) {
	family := int32(binary.LittleEndian.Uint32(buf[darwinExOffSOIFamily : darwinExOffSOIFamily+4]))
	vflag := buf[darwinExOffInsiVFlag]
	switch family {
	case darwinExAFInet:
		if vflag != 0 && vflag&darwinExIniIPv4 == 0 {
			return netip.Addr{}, false
		}
		var b4 [4]byte
		copy(b4[:], buf[darwinExOffInsiFAddr4:darwinExOffInsiFAddr4+4])
		return netip.AddrFrom4(b4), true
	case darwinExAFInet6:
		if vflag&darwinExIniIPv6 != 0 {
			var b16 [16]byte
			copy(b16[:], buf[darwinExOffInsiFAddr6:darwinExOffInsiFAddr6+16])
			return netip.AddrFrom16(b16), true
		}
		if vflag&darwinExIniIPv4 != 0 {
			var b4 [4]byte
			copy(b4[:], buf[darwinExOffInsiFAddr4:darwinExOffInsiFAddr4+4])
			return netip.AddrFrom4(b4), true
		}
	}
	return netip.Addr{}, false
}
