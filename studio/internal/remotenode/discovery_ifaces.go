package remotenode

import (
	"context"
	"net"
	"strconv"
	"strings"

	"inferyard/studio/internal/remote"
)

var (
	ignoredDiscoveryIfacePrefixes = []string{
		"docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "podman",
		"bridge", "vmenet", "vmnet", "vboxnet", "awdl", "llw",
		"tun", "utun", "wintun", "tailscale", "wg",
	}
	ignoredDiscoveryVEthernetTokens = []string{"wsl", "default switch", "dockernat", "nat"}
)

// LANBroadcastPair holds an active non-virtual LAN interface's IPv4 address
// and its directed subnet broadcast address.
type LANBroadcastPair struct {
	LocalIP   string
	Broadcast string
}

type discoverySocketEntry struct {
	conn  net.PacketConn
	dests []*net.UDPAddr
}

type netInterfaceSnapshot struct {
	name  string
	flags net.Flags
	addrs []net.Addr
}

func isVirtualBridgeInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(lower, "vethernet") {
		for _, token := range ignoredDiscoveryVEthernetTokens {
			if strings.Contains(lower, token) {
				return true
			}
		}
		return false
	}
	for _, prefix := range ignoredDiscoveryIfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isFilteredDiscoveryIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return true
	}
	return ip4.IsLoopback() ||
		ip4.IsUnspecified() ||
		ip4.IsMulticast() ||
		ip4.IsLinkLocalUnicast() ||
		ip4.IsLinkLocalMulticast() ||
		(ip4[0] == 198 && (ip4[1]&0xfe) == 18)
}

func ipv4DirectedBroadcast(ip4 net.IP, mask net.IPMask) (string, bool) {
	if len(ip4) != net.IPv4len {
		return "", false
	}
	m := mask
	if len(m) == net.IPv6len {
		m = m[12:16]
	}
	if len(m) != net.IPv4len {
		return "", false
	}
	ones, bits := net.IPMask(m).Size()
	if bits != 32 || ones >= 31 {
		return "", false
	}
	bcast := make(net.IP, net.IPv4len)
	for i := range net.IPv4len {
		bcast[i] = ip4[i] | ^m[i]
	}
	return bcast.String(), true
}

// ActiveLANIPv4Broadcasts returns (local IPv4, directed broadcast) pairs for
// active non-virtual LAN interfaces with IPv4 prefix length < 31.
func ActiveLANIPv4Broadcasts() []LANBroadcastPair {
	rawIfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	snaps := make([]netInterfaceSnapshot, 0, len(rawIfaces))
	for _, iface := range rawIfaces {
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		snaps = append(snaps, netInterfaceSnapshot{
			name:  iface.Name,
			flags: iface.Flags,
			addrs: addrs,
		})
	}
	return activeLANIPv4BroadcastsFrom(snaps)
}

func activeLANIPv4BroadcastsFrom(ifaces []netInterfaceSnapshot) []LANBroadcastPair {
	pairs := make([]LANBroadcastPair, 0, len(ifaces))
	seen := make(map[LANBroadcastPair]struct{}, len(ifaces))
	for _, iface := range ifaces {
		if iface.flags&net.FlagUp == 0 || isVirtualBridgeInterface(iface.name) {
			continue
		}
		pairs = appendIfaceBroadcastPairs(pairs, seen, iface.addrs)
	}
	return pairs
}

func appendIfaceBroadcastPairs(
	pairs []LANBroadcastPair, seen map[LANBroadcastPair]struct{}, addrs []net.Addr,
) []LANBroadcastPair {
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipNet.IP.To4()
		if isFilteredDiscoveryIPv4(ip4) {
			continue
		}
		bcast, ok := ipv4DirectedBroadcast(ip4, ipNet.Mask)
		if !ok {
			continue
		}
		pair := LANBroadcastPair{LocalIP: ip4.String(), Broadcast: bcast}
		if _, dup := seen[pair]; !dup {
			seen[pair] = struct{}{}
			pairs = append(pairs, pair)
		}
	}
	return pairs
}

func resolveUDPTargets(targets []string) []*net.UDPAddr {
	seen := make(map[string]struct{}, len(targets))
	out := make([]*net.UDPAddr, 0, len(targets))
	for _, raw := range targets {
		addr, err := net.ResolveUDPAddr("udp4", raw)
		if err != nil || addr.IP == nil || addr.Port < 1 || addr.Port > 65535 {
			continue
		}
		key := addr.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, addr)
	}
	return out
}

func broadcastTargetsForPort(lanPairs []LANBroadcastPair, port int) []string {
	portStr := strconv.Itoa(port)
	hosts := make([]string, 0, len(lanPairs)+3)
	for _, pair := range lanPairs {
		if pair.Broadcast != "" {
			hosts = append(hosts, net.JoinHostPort(pair.Broadcast, portStr))
		}
	}
	hosts = append(hosts,
		net.JoinHostPort(remote.DiscoveryMulticastAddr, portStr),
		net.JoinHostPort("255.255.255.255", portStr),
		net.JoinHostPort("127.0.0.1", portStr),
	)
	return dedupeStrings(hosts)
}

func openDiscoverySockets(
	ctx context.Context, port int, explicitTargets []string,
) []discoverySocketEntry {
	var lanPairs []LANBroadcastPair
	defaultTargets := explicitTargets
	if len(defaultTargets) == 0 {
		lanPairs = ActiveLANIPv4Broadcasts()
		defaultTargets = broadcastTargetsForPort(lanPairs, port)
	}
	entries := make([]discoverySocketEntry, 0, 1+len(lanPairs))
	if conn, err := openDiscoveryUDPSocket(ctx, "0.0.0.0"); err == nil {
		entries = append(entries, discoverySocketEntry{
			conn:  conn,
			dests: resolveUDPTargets(defaultTargets),
		})
	}
	portStr := strconv.Itoa(port)
	for _, pair := range lanPairs {
		conn, err := openDiscoveryUDPSocket(ctx, pair.LocalIP)
		if err != nil {
			continue
		}
		perIface := dedupeStrings([]string{
			net.JoinHostPort(pair.Broadcast, portStr),
			net.JoinHostPort(remote.DiscoveryMulticastAddr, portStr),
			net.JoinHostPort("255.255.255.255", portStr),
		})
		entries = append(entries, discoverySocketEntry{
			conn:  conn,
			dests: resolveUDPTargets(perIface),
		})
	}
	return entries
}
