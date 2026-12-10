//go:build darwin

package platforms

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net/netip"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Verified against MacOSX.sdk <sys/proc_info.h> on both arm64 and x86_64:
//
//	sizeof(proc_fdinfo)=8 (proc_fd@0, proc_fdtype@4)
//	sizeof(socket_fdinfo)=792
//	psi.soi_family@184, psi.soi_kind@256
//	psi.soi_proto.pri_tcp.tcpsi_ini.insi_lport@268 (network-order uint16 in low 16 bits)
//	psi.soi_proto.pri_tcp.tcpsi_ini.insi_vflag@288
//	psi.soi_proto.pri_tcp.tcpsi_ini.insi_laddr.ina_6@312 (16 bytes)
//	psi.soi_proto.pri_tcp.tcpsi_ini.insi_laddr.ina_46.i46a_addr4@324 (4 bytes)
//	psi.soi_proto.pri_tcp.tcpsi_state@344
const (
	darwinSDProcPIDListFDs      int32  = 1
	darwinSDProcPIDFDSocketInfo int32  = 3
	darwinSDProxFDTypeSocket    uint32 = 2
	darwinSDSockInfoTCP         int32  = 2
	darwinSDTCPStateListen      int32  = 1
	darwinSDIniIPv4             uint8  = 0x1
	darwinSDIniIPv6             uint8  = 0x2
	darwinSDAFInet              int32  = 2
	darwinSDAFInet6             int32  = 30
	darwinSDProcFDInfoSize             = 8
	darwinSDSocketFDInfoSize    int32  = 792
	darwinSDOffsetSOIFamily            = 184
	darwinSDOffsetSOIKind              = 256
	darwinSDOffsetInsiLPort            = 268
	darwinSDOffsetInsiVFlag            = 288
	darwinSDOffsetInsiLAddr6           = 312
	darwinSDOffsetInsiLAddr4           = 324
	darwinSDOffsetTCPSIState           = 344
)

type darwinProcFDInfo struct {
	FD     int32
	FDType uint32
}

type darwinServiceDiscoveryFuncs struct {
	pidfdinfo func(pid int32, fd int32, flavor int32, buf unsafe.Pointer, size int32) int32
	errnoPtr  func() *int32
}

var loadDarwinServiceDiscovery = sync.OnceValues(func() (darwinServiceDiscoveryFuncs, error) {
	procHandle, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinServiceDiscoveryFuncs{}, err
	}
	sysHandle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinServiceDiscoveryFuncs{}, err
	}
	var fn darwinServiceDiscoveryFuncs
	purego.RegisterLibFunc(&fn.pidfdinfo, procHandle, "proc_pidfdinfo")
	purego.RegisterLibFunc(&fn.errnoPtr, sysHandle, "__error")
	return fn, nil
})

func callDarwinPIDInfo(
	fn darwinLibprocFuncs,
	sdFn darwinServiceDiscoveryFuncs,
	pid int32,
	flavor int32,
	buf unsafe.Pointer,
	size int32,
) (int32, syscall.Errno) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	*sdFn.errnoPtr() = 0
	ret := fn.pidinfo(pid, flavor, 0, buf, size)
	return ret, syscall.Errno(*sdFn.errnoPtr())
}

func callDarwinPIDFDInfo(
	sdFn darwinServiceDiscoveryFuncs,
	pid int32,
	fd int32,
	buf unsafe.Pointer,
	size int32,
) (int32, syscall.Errno) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	*sdFn.errnoPtr() = 0
	ret := sdFn.pidfdinfo(pid, fd, darwinSDProcPIDFDSocketInfo, buf, size)
	return ret, syscall.Errno(*sdFn.errnoPtr())
}

func callDarwinPIDPathErrno(fn darwinLibprocFuncs, sdFn darwinServiceDiscoveryFuncs, pid int32) (int32, syscall.Errno) {
	var buf [darwinProcPIDPathMaxSize]byte
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	*sdFn.errnoPtr() = 0
	ret := fn.pidpath(pid, unsafe.Pointer(&buf[0]), darwinProcPIDPathMaxSize)
	return ret, syscall.Errno(*sdFn.errnoPtr())
}

func parseDarwinSocketFDInfo(buf []byte) (listenerEndpoint, bool) {
	if len(buf) < int(darwinSDSocketFDInfoSize) {
		return listenerEndpoint{}, false
	}
	soiKind := int32(binary.LittleEndian.Uint32(buf[darwinSDOffsetSOIKind : darwinSDOffsetSOIKind+4]))
	if soiKind != darwinSDSockInfoTCP {
		return listenerEndpoint{}, false
	}
	tcpState := int32(binary.LittleEndian.Uint32(buf[darwinSDOffsetTCPSIState : darwinSDOffsetTCPSIState+4]))
	if tcpState != darwinSDTCPStateListen {
		return listenerEndpoint{}, false
	}
	port := int(binary.BigEndian.Uint16(buf[darwinSDOffsetInsiLPort : darwinSDOffsetInsiLPort+2]))
	if port < 1 || port > 65535 {
		return listenerEndpoint{}, false
	}
	soiFamily := int32(binary.LittleEndian.Uint32(buf[darwinSDOffsetSOIFamily : darwinSDOffsetSOIFamily+4]))
	vflag := buf[darwinSDOffsetInsiVFlag]

	var addr netip.Addr
	switch soiFamily {
	case darwinSDAFInet:
		if vflag != 0 && vflag&darwinSDIniIPv4 == 0 {
			return listenerEndpoint{}, false
		}
		var b4 [4]byte
		copy(b4[:], buf[darwinSDOffsetInsiLAddr4:darwinSDOffsetInsiLAddr4+4])
		addr = netip.AddrFrom4(b4)
	case darwinSDAFInet6:
		if vflag&darwinSDIniIPv6 != 0 {
			var b16 [16]byte
			copy(b16[:], buf[darwinSDOffsetInsiLAddr6:darwinSDOffsetInsiLAddr6+16])
			addr = netip.AddrFrom16(b16)
		} else if vflag&darwinSDIniIPv4 != 0 {
			var b4 [4]byte
			copy(b4[:], buf[darwinSDOffsetInsiLAddr4:darwinSDOffsetInsiLAddr4+4])
			addr = netip.AddrFrom4(b4)
		} else {
			return listenerEndpoint{}, false
		}
	default:
		return listenerEndpoint{}, false
	}

	host, ok := loopbackHostAddr(addr)
	if !ok {
		return listenerEndpoint{}, false
	}
	return listenerEndpoint{Host: host, Port: port}, true
}

func darwinProcessTCPListeners(
	pid int,
	fn darwinLibprocFuncs,
	sdFn darwinServiceDiscoveryFuncs,
) ([]listenerEndpoint, bool) {
	capBytes, eno := callDarwinPIDInfo(fn, sdFn, int32(pid), darwinSDProcPIDListFDs, nil, 0)
	if capBytes <= 0 {
		return nil, eno != 0
	}
	var fds []darwinProcFDInfo
	var got int32
	capCount := max(int(capBytes)/darwinSDProcFDInfoSize, 1) + 16
	for attempt := 0; attempt < 3; attempt++ {
		fds = make([]darwinProcFDInfo, capCount)
		got, eno = callDarwinPIDInfo(
			fn, sdFn, int32(pid), darwinSDProcPIDListFDs,
			unsafe.Pointer(&fds[0]), int32(len(fds)*darwinSDProcFDInfoSize),
		)
		if got <= 0 {
			return nil, eno != 0
		}
		if int(got) < len(fds)*darwinSDProcFDInfoSize {
			break
		}
		capCount *= 2
	}

	var listeners []listenerEndpoint
	var sockBuf [darwinSDSocketFDInfoSize]byte
	count := min(int(got)/darwinSDProcFDInfoSize, len(fds))
	for i := 0; i < count; i++ {
		if fds[i].FDType != darwinSDProxFDTypeSocket {
			continue
		}
		n, fdErr := callDarwinPIDFDInfo(sdFn, int32(pid), fds[i].FD, unsafe.Pointer(&sockBuf[0]), darwinSDSocketFDInfoSize)
		if n != darwinSDSocketFDInfoSize {
			if n <= 0 && (fdErr == syscall.EPERM || fdErr == syscall.EACCES || fdErr == syscall.ESRCH) {
				return nil, true
			}
			continue
		}
		if ep, ok := parseDarwinSocketFDInfo(sockBuf[:]); ok {
			listeners = append(listeners, ep)
		}
	}
	return listeners, false
}

func darwinDiscoveryExecutable(
	pid int,
	fn darwinLibprocFuncs,
	sdFn darwinServiceDiscoveryFuncs,
) (exe string, identityUnavailable bool, ownershipIncomplete bool) {
	path, err := ProcessExecutable(pid)
	if err == nil {
		return path, false, false
	}
	if errors.Is(err, os.ErrNotExist) {
		return "", false, true
	}
	// ProcessExecutable maps all non-ESRCH failures to ErrPermission; distinguish
	// unlinked/unavailable binary paths (ENOENT -> empty exe in psutil) from EPERM/ESRCH.
	n, eno := callDarwinPIDPathErrno(fn, sdFn, int32(pid))
	if n <= 0 && eno == syscall.ENOENT {
		return "", true, false
	}
	return "", false, true
}

func collectListenersPlatform(ctx context.Context) ([]listenerProcess, map[string]struct{}, error) {
	fn, err := loadDarwinLibproc()
	if err != nil {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}
	sdFn, err := loadDarwinServiceDiscovery()
	if err != nil {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}
	pids, err := ListAllPIDs()
	if err != nil {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}

	limitations := make(map[string]struct{})
	processes := make([]listenerProcess, 0)
	seen := make(map[int]struct{}, len(pids))
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if pid <= 0 || pid > math.MaxInt32 {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}

		ticks, err := StartTicks(pid)
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		listeners, incomplete := darwinProcessTCPListeners(pid, fn, sdFn)
		if incomplete {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		if len(listeners) == 0 {
			continue
		}
		exe, idUnavail, ownIncomp := darwinDiscoveryExecutable(pid, fn, sdFn)
		if ownIncomp {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		if idUnavail {
			limitations["process_identity_unavailable"] = struct{}{}
			continue
		}
		name := executableBaseName(exe)
		afterTicks, err := StartTicks(pid)
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		if name == "" || ticks <= 0 || afterTicks != ticks {
			limitations["process_identity_unavailable"] = struct{}{}
			continue
		}
		processes = append(processes, buildListenerProcess(pid, name, ticks, listeners, exe))
	}
	return processes, limitations, nil
}
