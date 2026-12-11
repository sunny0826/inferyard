//go:build windows

package remotenode

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winExAFInet             uint32 = 2
	winExAFInet6            uint32 = 23
	winExTableOwnerPIDConns uint32 = 4
	winExMIBTCPStateEstab   uint32 = 5
	winExTCP4RowSize               = 24
	winExTCP6RowSize               = 56
)

var (
	winExIphlpapi             = windows.NewLazySystemDLL("iphlpapi.dll")
	winExProcGetExtendedTable = winExIphlpapi.NewProc("GetExtendedTcpTable")
)

func listProcessTreeEstablishedTCP(pids []int) ([]tcpEstablishedConn, error) {
	pidSet := make(map[int]struct{}, len(pids))
	for _, pid := range pids {
		pidSet[pid] = struct{}{}
	}
	var out []tcpEstablishedConn
	v4Buf, ok4 := fetchWindowsConnTable(winExAFInet)
	if !ok4 {
		return nil, errors.New("windows tcp4 table unavailable")
	}
	out = appendWindowsTCP4Conns(out, v4Buf, pidSet)
	if v6Buf, ok6 := fetchWindowsConnTable(winExAFInet6); ok6 {
		out = appendWindowsTCP6Conns(out, v6Buf, pidSet)
	}
	return out, nil
}

func fetchWindowsConnTable(af uint32) ([]byte, bool) {
	var size uint32
	r, _, _ := winExProcGetExtendedTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(winExTableOwnerPIDConns), 0)
	switch windows.Errno(r) {
	case windows.NO_ERROR, windows.ERROR_NO_DATA:
		return nil, true
	case windows.ERROR_INSUFFICIENT_BUFFER:
	default:
		return nil, false
	}
	for range 6 {
		if size < 4 {
			return nil, true
		}
		buf := make([]byte, size)
		r, _, _ = winExProcGetExtendedTable.Call(
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(winExTableOwnerPIDConns), 0,
		)
		if windows.Errno(r) == windows.NO_ERROR {
			return buf, true
		}
		if windows.Errno(r) == windows.ERROR_NO_DATA {
			return nil, true
		}
		if windows.Errno(r) != windows.ERROR_INSUFFICIENT_BUFFER {
			return nil, false
		}
	}
	return nil, false
}

func appendWindowsTCP4Conns(out []tcpEstablishedConn, buf []byte, pids map[int]struct{}) []tcpEstablishedConn {
	if len(buf) < 4 {
		return out
	}
	count := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	if 4+count*winExTCP4RowSize > uint64(len(buf)) {
		return out
	}
	for i := uint64(0); i < count; i++ {
		row := buf[4+i*winExTCP4RowSize : 4+(i+1)*winExTCP4RowSize]
		if binary.LittleEndian.Uint32(row[0:4]) != winExMIBTCPStateEstab {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(row[20:24]))
		if _, ok := pids[pid]; !ok {
			continue
		}
		lport := int(binary.BigEndian.Uint16(row[8:10]))
		rport := int(binary.BigEndian.Uint16(row[16:18]))
		var r4 [4]byte
		copy(r4[:], row[12:16])
		out = append(out, tcpEstablishedConn{localPort: lport, remoteIP: netip.AddrFrom4(r4), remotePort: rport})
	}
	return out
}

func appendWindowsTCP6Conns(out []tcpEstablishedConn, buf []byte, pids map[int]struct{}) []tcpEstablishedConn {
	if len(buf) < 4 {
		return out
	}
	count := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	if 4+count*winExTCP6RowSize > uint64(len(buf)) {
		return out
	}
	for i := uint64(0); i < count; i++ {
		row := buf[4+i*winExTCP6RowSize : 4+(i+1)*winExTCP6RowSize]
		if binary.LittleEndian.Uint32(row[48:52]) != winExMIBTCPStateEstab {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(row[52:56]))
		if _, ok := pids[pid]; !ok {
			continue
		}
		lport := int(binary.BigEndian.Uint16(row[20:22]))
		rport := int(binary.BigEndian.Uint16(row[44:46]))
		var r16 [16]byte
		copy(r16[:], row[24:40])
		out = append(out, tcpEstablishedConn{localPort: lport, remoteIP: netip.AddrFrom16(r16), remotePort: rport})
	}
	return out
}
