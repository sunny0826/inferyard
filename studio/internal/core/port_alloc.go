package core

import (
	"errors"
	"net"
	"strconv"
	"sync"
)

// DefaultBenchmarkPort is the default loopback port used for benchmark model services.
const DefaultBenchmarkPort = 48857

var reservePortFunc = listenLoopbackPort
var reservePortOnHostFunc = listenPortOnHost

var (
	processReservedPortsMu sync.Mutex
	processReservedPorts   = map[int]bool{}
)

func claimProcessPort(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	processReservedPortsMu.Lock()
	defer processReservedPortsMu.Unlock()
	if processReservedPorts[port] {
		return false
	}
	processReservedPorts[port] = true
	return true
}

func releaseProcessPort(port int) {
	if port <= 0 {
		return
	}
	processReservedPortsMu.Lock()
	delete(processReservedPorts, port)
	processReservedPortsMu.Unlock()
}

func isProcessPortReserved(port int) bool {
	processReservedPortsMu.Lock()
	defer processReservedPortsMu.Unlock()
	return processReservedPorts[port]
}

func addProcessReservedPorts(exclude map[int]bool) {
	processReservedPortsMu.Lock()
	for p := range processReservedPorts {
		exclude[p] = true
	}
	processReservedPortsMu.Unlock()
}

func listenLoopbackPort(port int) (int, error) {
	return listenTCPPort("127.0.0.1", port)
}

func listenTCPPort(host string, port int) (int, error) {
	if host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, errors.New("unexpected listener address")
	}
	return addr.Port, nil
}

func listenPortOnHost(host string, port int) (int, error) {
	if host == "" || host == "127.0.0.1" || host == "localhost" {
		return reservePortFunc(port)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if port > 0 {
			if _, err := reservePortFunc(port); err != nil {
				return 0, err
			}
			return listenTCPPort(host, port)
		}
		allocated, err := listenTCPPort(host, 0)
		if err != nil {
			return 0, err
		}
		if _, err := reservePortFunc(allocated); err != nil {
			return 0, err
		}
		return allocated, nil
	}
	return listenTCPPort(host, port)
}

// ChooseFreeLoopbackPort returns preferred if it can be bound on 127.0.0.1,
// or falls back to an available ephemeral loopback port when preferred is occupied.
func ChooseFreeLoopbackPort(preferred int) (int, error) {
	return ChooseFreePortExcluding("127.0.0.1", preferred, nil)
}

// ChooseFreePortExcluding returns preferred if it is not in exclude and can be bound on host,
// otherwise allocates an ephemeral port on host not in exclude.
func ChooseFreePortExcluding(host string, preferred int, exclude map[int]bool) (int, error) {
	if host == "" {
		host = "127.0.0.1"
	}
	if preferred >= 1 && preferred <= 65535 && !exclude[preferred] && !isProcessPortReserved(preferred) {
		if port, err := reservePortOnHostFunc(host, preferred); err == nil && port > 0 && !exclude[port] && !isProcessPortReserved(port) {
			return port, nil
		}
	}
	for range 32 {
		port, err := reservePortOnHostFunc(host, 0)
		if err != nil {
			return 0, err
		}
		if port > 0 && !exclude[port] && !isProcessPortReserved(port) {
			return port, nil
		}
	}
	return 0, errors.New("no free port available")
}

func checkBindPortAvailable(host string, port int) error {
	if host == "" {
		host = "127.0.0.1"
	}
	_, err := reservePortOnHostFunc(host, port)
	return err
}
