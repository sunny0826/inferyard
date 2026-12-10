//go:build windows

package platforms

import (
	"context"
	"encoding/binary"
	"net/netip"
	"sort"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	windowsTCPTableOwnerPIDListener uint32 = 3
	windowsMIBTCPStateListen        uint32 = 2
	windowsTCP4RowSize                     = 24
	windowsTCP6RowSize                     = 56
)

var (
	modIphlpapi             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIphlpapi.NewProc("GetExtendedTcpTable")
)

func fetchWindowsExtendedTCPTable(af uint32, ipv6 bool) ([]byte, bool, bool) {
	var size uint32
	r, _, _ := procGetExtendedTcpTable.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(af),
		uintptr(windowsTCPTableOwnerPIDListener),
		0,
	)
	switch windows.Errno(r) {
	case windows.ERROR_NO_DATA:
		return nil, true, false
	case windows.ERROR_NOT_SUPPORTED, windows.WSAEAFNOSUPPORT:
		if ipv6 {
			return nil, false, false
		}
		return nil, false, true
	case windows.NO_ERROR:
		return nil, true, false
	case windows.ERROR_INSUFFICIENT_BUFFER:
	default:
		return nil, false, true
	}

	for attempt := 0; attempt < 6; attempt++ {
		if size < 4 {
			return nil, true, false
		}
		buf := make([]byte, size)
		r, _, _ = procGetExtendedTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
			uintptr(af),
			uintptr(windowsTCPTableOwnerPIDListener),
			0,
		)
		switch windows.Errno(r) {
		case windows.NO_ERROR:
			return buf, true, false
		case windows.ERROR_NO_DATA:
			return nil, true, false
		case windows.ERROR_INSUFFICIENT_BUFFER:
			continue
		default:
			return nil, false, true
		}
	}
	return nil, false, true
}

func parseWindowsTCP4Table(buf []byte, byPID map[int][]listenerEndpoint) bool {
	if len(buf) < 4 {
		return len(buf) == 0
	}
	count := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	if 4+count*windowsTCP4RowSize > uint64(len(buf)) {
		return false
	}
	for i := uint64(0); i < count; i++ {
		row := buf[4+i*windowsTCP4RowSize : 4+(i+1)*windowsTCP4RowSize]
		state := binary.LittleEndian.Uint32(row[0:4])
		if state != windowsMIBTCPStateListen {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(row[20:24]))
		if pid <= 0 {
			continue
		}
		port := int(binary.BigEndian.Uint16(row[8:10]))
		if port < 1 || port > 65535 {
			continue
		}
		var b4 [4]byte
		copy(b4[:], row[4:8])
		if host, ok := loopbackHostAddr(netip.AddrFrom4(b4)); ok {
			byPID[pid] = append(byPID[pid], listenerEndpoint{Host: host, Port: port})
		}
	}
	return true
}

func parseWindowsTCP6Table(buf []byte, byPID map[int][]listenerEndpoint) bool {
	if len(buf) < 4 {
		return len(buf) == 0
	}
	count := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	if 4+count*windowsTCP6RowSize > uint64(len(buf)) {
		return false
	}
	for i := uint64(0); i < count; i++ {
		row := buf[4+i*windowsTCP6RowSize : 4+(i+1)*windowsTCP6RowSize]
		state := binary.LittleEndian.Uint32(row[48:52])
		if state != windowsMIBTCPStateListen {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(row[52:56]))
		if pid <= 0 {
			continue
		}
		port := int(binary.BigEndian.Uint16(row[20:22]))
		if port < 1 || port > 65535 {
			continue
		}
		var b16 [16]byte
		copy(b16[:], row[0:16])
		if host, ok := loopbackHostAddr(netip.AddrFrom16(b16)); ok {
			byPID[pid] = append(byPID[pid], listenerEndpoint{Host: host, Port: port})
		}
	}
	return true
}

func collectListenersPlatform(ctx context.Context) ([]listenerProcess, map[string]struct{}, error) {
	byPID := make(map[int][]listenerEndpoint)
	limitations := make(map[string]struct{})
	readable := 0

	if raw4, ok4, incomplete4 := fetchWindowsExtendedTCPTable(windows.AF_INET, false); ok4 {
		readable++
		if !parseWindowsTCP4Table(raw4, byPID) {
			limitations["listener_table_incomplete"] = struct{}{}
		}
	} else if incomplete4 {
		limitations["listener_table_incomplete"] = struct{}{}
	}

	if raw6, ok6, incomplete6 := fetchWindowsExtendedTCPTable(windows.AF_INET6, true); ok6 {
		readable++
		if !parseWindowsTCP6Table(raw6, byPID) {
			limitations["listener_table_incomplete"] = struct{}{}
		}
	} else if incomplete6 {
		limitations["listener_table_incomplete"] = struct{}{}
	}

	if readable == 0 {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}
	if len(byPID) == 0 {
		return nil, limitations, nil
	}

	pids := make([]int, 0, len(byPID))
	for pid := range byPID {
		pids = append(pids, pid)
	}
	sort.Ints(pids)

	processes := make([]listenerProcess, 0, len(pids))
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		ticks, err := StartTicks(pid)
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		exe, err := ProcessExecutable(pid)
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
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
		processes = append(processes, buildListenerProcess(pid, name, ticks, byPID[pid], exe))
	}
	return processes, limitations, nil
}
