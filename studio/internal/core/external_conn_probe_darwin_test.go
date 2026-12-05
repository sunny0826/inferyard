//go:build darwin

package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExternalConnProbeHelperProcess(t *testing.T) {
	if os.Getenv("INFERYARD_TEST_CONN_HELPER") != "1" {
		return
	}
	addr := strings.TrimSpace(os.Getenv("INFERYARD_TEST_CONN_ADDR"))
	if addr == "" {
		os.Exit(2)
	}
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dial %s: %v\n", addr, err)
		os.Exit(3)
	}
	defer conn.Close()
	if _, err := fmt.Fprintln(os.Stdout, "ready"); err != nil {
		os.Exit(4)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestDarwinExternalConnProbeRealLibprocAndLsof(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	port := ln.Addr().(*net.TCPAddr).Port
	selfPID := os.Getpid()

	idle, ok := probeServerPortIdleNative(port, []int{selfPID})
	if !ok || idle.Status != ExclusivityExclusive || idle.Port != port {
		t.Fatalf("expected native libproc idle exclusive on port %d, got probe=%+v ok=%v", port, idle, ok)
	}

	var (
		mu       sync.Mutex
		accepted []net.Conn
	)
	acceptedCh := make(chan struct{}, 1)
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			mu.Lock()
			accepted = append(accepted, c)
			mu.Unlock()
			select {
			case acceptedCh <- struct{}{}:
			default:
			}
		}
	}()
	closeAccepted := func() {
		mu.Lock()
		conns := accepted
		accepted = nil
		mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	}
	t.Cleanup(closeAccepted)

	cmd := exec.Command(os.Args[0], "-test.run=^TestExternalConnProbeHelperProcess$")
	cmd.Env = append(os.Environ(),
		"INFERYARD_TEST_CONN_HELPER=1",
		"INFERYARD_TEST_CONN_ADDR="+ln.Addr().String(),
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper child: %v", err)
	}
	var waitErr error
	waitDone := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-waitDone
		}
	})

	readyCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		readyCh <- strings.TrimSpace(line)
	}()
	select {
	case line := <-readyCh:
		if line != "ready" {
			t.Fatalf("unexpected helper handshake %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for helper child TCP connection")
	}
	select {
	case <-acceptedCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for server accept")
	}

	if activeProbe, activeOK := probeServerPortIdleNative(port, []int{selfPID}); activeOK {
		t.Fatalf("expected native libproc fast-path to yield on ESTABLISHED socket, got %+v", activeProbe)
	}

	origDescendants := descendantPIDsFunc
	t.Cleanup(func() { descendantPIDsFunc = origDescendants })

	// Simulate an unrelated external client by disabling descendant filtering: real lsof must report the peer PID.
	descendantPIDsFunc = func(int) []int { return nil }
	ext := ProbePortExternalConnections(context.Background(), port, []int{selfPID})
	wantPIDToken := fmt.Sprintf("PID %d", cmd.Process.Pid)
	if ext.Status != ExclusivityExternal || ext.Count < 1 || ext.Port != port {
		t.Fatalf("expected external client detection via real lsof, got %+v", ext)
	}
	foundChild := false
	for _, client := range ext.Clients {
		if strings.Contains(client, wantPIDToken) {
			foundChild = true
			break
		}
	}
	if !foundChild {
		t.Fatalf("expected real lsof clients %v to identify %q", ext.Clients, wantPIDToken)
	}

	// With real descendant filtering restored, Studio's own child process is recognized as non-external.
	descendantPIDsFunc = origDescendants
	owned := ProbePortExternalConnections(context.Background(), port, []int{selfPID})
	if owned.Status != ExclusivityExclusive {
		t.Fatalf("expected descendant client to be excluded as exclusive, got %+v", owned)
	}

	_ = stdin.Close()
	closeAccepted()
	select {
	case <-waitDone:
		if waitErr != nil {
			t.Fatalf("helper child exited with error: %v", waitErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for helper child exit")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		after, afterOK := probeServerPortIdleNative(port, []int{selfPID})
		if afterOK && after.Status == ExclusivityExclusive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected port %d to return to idle exclusive after disconnect, got probe=%+v ok=%v", port, after, afterOK)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestDarwinExternalConnProbeErrorsAndLANPeer(t *testing.T) {
	if got := ProbePortExternalConnections(context.Background(), 0, nil); got.Status != ExclusivityUnknown {
		t.Fatalf("invalid port 0 must report unknown, got %+v", got)
	}
	if got := probePortUsingRunner(context.Background(), 18080, nil, func(context.Context, int) ([]byte, []byte, int, error) {
		return nil, nil, -1, exec.ErrNotFound
	}); got.Status != ExclusivityUnknown {
		t.Fatalf("missing lsof must report unknown, got %+v", got)
	}
	if got := probePortUsingRunner(context.Background(), 18080, nil, func(context.Context, int) ([]byte, []byte, int, error) {
		return nil, []byte("permission denied"), 1, errors.New("exit status 1")
	}); got.Status != ExclusivityUnknown {
		t.Fatalf("lsof error with stderr must report unknown, got %+v", got)
	}
	if got := probePortUsingRunner(context.Background(), 18080, nil, func(context.Context, int) ([]byte, []byte, int, error) {
		return nil, nil, 1, errors.New("exit status 1")
	}); got.Status != ExclusivityExclusive {
		t.Fatalf("empty lsof exit 1 must report exclusive, got %+v", got)
	}

	lsofLAN := strings.Join([]string{
		"p4242",
		"cllama-server",
		"n127.0.0.1:18080->127.0.0.1:51000",
		"n192.168.1.10:18080->192.168.1.42:51001",
	}, "\n")
	clients := parseLsofEstablished([]byte(lsofLAN), map[int]bool{4242: true})
	if len(clients) != 1 || clients[0] != "LAN (192.168.1.42)" {
		t.Fatalf("expected single LAN peer client, got %v", clients)
	}
}
