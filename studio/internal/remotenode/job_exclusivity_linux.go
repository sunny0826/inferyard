//go:build linux

package remotenode

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func listProcessTreeEstablishedTCP(pids []int) ([]tcpEstablishedConn, error) {
	byInode := make(map[string]tcpEstablishedConn)
	readable := 0
	if parseLinuxEstablishedTable("/proc/net/tcp", false, byInode) {
		readable++
	}
	if parseLinuxEstablishedTable("/proc/net/tcp6", true, byInode) {
		readable++
	}
	if readable == 0 {
		return nil, errors.New("proc tcp table unreadable")
	}
	if len(byInode) == 0 {
		return nil, nil
	}
	var out []tcpEstablishedConn
	for _, pid := range pids {
		out = append(out, matchLinuxPIDEstablishedSockets(pid, byInode)...)
	}
	return out, nil
}

func matchLinuxPIDEstablishedSockets(pid int, byInode map[string]tcpEstablishedConn) []tcpEstablishedConn {
	fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return nil
	}
	var out []tcpEstablishedConn
	for _, ent := range entries {
		target, err := os.Readlink(filepath.Join(fdDir, ent.Name()))
		if err != nil || !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
			continue
		}
		inode := target[len("socket:[") : len(target)-1]
		if conn, ok := byInode[inode]; ok {
			out = append(out, conn)
		}
	}
	return out
}

func parseLinuxEstablishedTable(path string, ipv6 bool, out map[string]tcpEstablishedConn) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	lines := strings.Split(string(raw), "\n")
	for i := 1; i < len(lines); i++ {
		fields := strings.Fields(lines[i])
		if len(fields) < 10 || fields[3] != "01" {
			continue
		}
		_, lport, okL := parseLinuxHexEndpoint(fields[1], ipv6)
		raddr, rport, okR := parseLinuxHexEndpoint(fields[2], ipv6)
		if !okL || !okR {
			continue
		}
		out[fields[9]] = tcpEstablishedConn{localPort: lport, remoteIP: raddr, remotePort: rport}
	}
	return true
}

func parseLinuxHexEndpoint(token string, ipv6 bool) (netip.Addr, int, bool) {
	ipHex, portHex, ok := strings.Cut(token, ":")
	if !ok {
		return netip.Addr{}, 0, false
	}
	p64, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil || p64 == 0 {
		return netip.Addr{}, 0, false
	}
	addr, ok := parseLinuxHexAddr(ipHex, ipv6)
	if !ok {
		return netip.Addr{}, 0, false
	}
	return addr, int(p64), true
}

func parseLinuxHexAddr(ipHex string, ipv6 bool) (netip.Addr, bool) {
	b, err := hex.DecodeString(ipHex)
	if err != nil {
		return netip.Addr{}, false
	}
	if !ipv6 {
		if len(b) != 4 {
			return netip.Addr{}, false
		}
		var out [4]byte
		binary.LittleEndian.PutUint32(out[:], binary.BigEndian.Uint32(b))
		return netip.AddrFrom4(out), true
	}
	if len(b) != 16 {
		return netip.Addr{}, false
	}
	var out [16]byte
	for i := 0; i < 16; i += 4 {
		binary.LittleEndian.PutUint32(out[i:i+4], binary.BigEndian.Uint32(b[i:i+4]))
	}
	return netip.AddrFrom16(out), true
}
