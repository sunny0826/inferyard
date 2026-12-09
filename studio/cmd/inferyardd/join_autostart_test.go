package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
	"inferyard/studio/internal/remotenode"
)

func TestNodeJoinFlagParsingAndValidation(t *testing.T) {
	validCases := []struct {
		name     string
		args     []string
		wantCode string
		wantHubs []string
		wantHint string
		wantPort int
		wantJSON bool
	}{
		{
			name:     "positional before flags",
			args:     []string{"123-456", "--hub", "127.0.0.1:48860", "--no-autostart", "--json"},
			wantCode: "123456",
			wantHubs: []string{"127.0.0.1:48860"},
			wantJSON: true,
		},
		{
			name:     "positional after flags",
			args:     []string{"--hub", "127.0.0.1:48860", "--source-hint", "Tailscale", "--discover-port", "48861", "987 654"},
			wantCode: "987654",
			wantHubs: []string{"127.0.0.1:48860"},
			wantHint: "Tailscale",
			wantPort: 48861,
		},
		{
			name:     "matching positional and --code",
			args:     []string{"123-456", "--code", "123456", "--hub", "a.local:48860,b.local:48861"},
			wantCode: "123456",
			wantHubs: []string{"a.local:48860", "b.local:48861"},
		},
		{
			name:     "flag only with --code=value",
			args:     []string{"--code=000-111", "--source-hint=LAN"},
			wantCode: "000111",
			wantHint: "LAN",
		},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			cfg, exitCode, ok := parseNodeJoinFlags(tc.args, &stderr)
			if !ok || exitCode != 0 {
				t.Fatalf("parseNodeJoinFlags(%v) failed: code=%d stderr=%s", tc.args, exitCode, stderr.String())
			}
			if cfg.code != tc.wantCode || !slices.Equal(cfg.hubs, tc.wantHubs) || cfg.sourceHint != tc.wantHint || cfg.discoverPort != tc.wantPort || cfg.jsonOutput != tc.wantJSON {
				t.Fatalf("parsed = %+v, want code=%q hubs=%v hint=%q port=%d json=%v", cfg, tc.wantCode, tc.wantHubs, tc.wantHint, tc.wantPort, tc.wantJSON)
			}
		})
	}

	invalidCases := [][]string{
		{},
		{"123456", "--code", "654321"},
		{"12345"},
		{"123456", "extra"},
		{"123456", "--discover-port", "0"},
		{"123456", "--discover-port", "70000"},
		{"123456", "--source-hint", "Bluetooth"},
		{"123456", "--ca-sha256", "not-hex"},
		{"123456", "--hub", "http://127.0.0.1:48860"},
	}
	for _, args := range invalidCases {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"node", "join"}, args...), &stdout, &stderr); code != 2 {
			t.Fatalf("node join %v exited %d, want 2 (stderr=%q)", args, code, stderr.String())
		}
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"node", "join", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("node join --help exited %d, want 0", code)
	}
}

func TestNodeJoinCLIRealHubLoopbackAndRejection(t *testing.T) {
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir:        t.TempDir(),
		ListenAddr:     "127.0.0.1:0",
		TunnelPortMin:  18450,
		TunnelPortMax:  18460,
		CandidateHosts: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	if err := hub.Start(context.Background()); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	events, unsub := hub.SubscribeEvents()
	t.Cleanup(unsub)
	session, err := hub.StartPairingSession(context.Background(), remote.PairingSessionOptions{TTL: time.Minute})
	if err != nil {
		t.Fatalf("StartPairingSession: %v", err)
	}
	_, udpPort, err := remotenode.ParseHubAddr(hub.Addr())
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		for ev := range events {
			if ev.Type == remote.HubEventPairingRequested && ev.Pairing != nil {
				_, _ = hub.DecidePairing(remote.PairingDecision{
					RequestID:   ev.Pairing.RequestID,
					Option:      remote.PairingApprove,
					DisplayName: "CLI-Node",
				})
				return
			}
		}
	}()

	stateDir := filepath.Join(t.TempDir(), "cli-join-state")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"node", "join", session.FormattedCode,
		"--discover-port", strconv.Itoa(udpPort),
		"--state-dir", stateDir,
		"--no-autostart",
		"--json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("node join CLI exited %d: stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	var result remotenode.JoinResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode node join JSON: %v\nraw=%s", err, stdout.String())
	}
	if result.NodeID == "" || result.StateDir != stateDir || result.Autostart.Mode != "none" {
		t.Fatalf("unexpected CLI JoinResult: %+v", result)
	}

	// Second session: rejected pairing must exit 2.
	session2, err := hub.StartPairingSession(context.Background(), remote.PairingSessionOptions{TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	events2, unsub2 := hub.SubscribeEvents()
	t.Cleanup(unsub2)
	go func() {
		for ev := range events2 {
			if ev.Type == remote.HubEventPairingRequested && ev.Pairing != nil {
				_, _ = hub.DecidePairing(remote.PairingDecision{
					RequestID: ev.Pairing.RequestID,
					Option:    remote.PairingReject,
				})
				return
			}
		}
	}()
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"node", "join", "--hub", hub.Addr(), "--ca-sha256", hub.CASha256(),
		"--state-dir", filepath.Join(t.TempDir(), "rejected"), "--no-autostart", session2.Code,
	}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "pair_rejected") {
		t.Fatalf("expected exit 2 with pair_rejected, got code=%d stderr=%q", code, stderr.String())
	}
}

func TestNodeAutostartCLIInstallAndUninstall(t *testing.T) {
	origFactory := newAutostartManager
	t.Cleanup(func() { newAutostartManager = origFactory })

	laDir := filepath.Join(t.TempDir(), "LaunchAgents")
	var recorded [][]string
	uid := 503
	newAutostartManager = func(stateDir string) *remotenode.AutostartManager {
		return &remotenode.AutostartManager{
			StateDir:    stateDir,
			GOOS:        "darwin",
			Directories: map[string]string{"launch_agents": laDir},
			UID:         &uid,
			Runner: func(_ context.Context, argv []string) ([]byte, error) {
				recorded = append(recorded, slices.Clone(argv))
				return nil, nil
			},
		}
	}

	stateDir := filepath.Join(t.TempDir(), "auto-state")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"node", "autostart", "install", "--state-dir", stateDir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("node autostart install exited %d: stderr=%s", code, stderr.String())
	}
	var instRes remotenode.AutostartResult
	if err := json.Unmarshal(stdout.Bytes(), &instRes); err != nil {
		t.Fatalf("decode install JSON: %v\nraw=%s", err, stdout.String())
	}
	if instRes.Mode != "launch_agent" || instRes.Path != filepath.Join(laDir, remotenode.LaunchAgentFilename) {
		t.Fatalf("unexpected install result: %+v", instRes)
	}
	if _, err := os.Stat(filepath.Join(stateDir, remotenode.AutostartMarkerFilename)); err != nil {
		t.Fatalf("expected autostart.json marker written: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"node", "autostart", "uninstall", "--state-dir", stateDir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("node autostart uninstall exited %d: stderr=%s", code, stderr.String())
	}
	var unRes remotenode.AutostartUninstallResult
	if err := json.Unmarshal(stdout.Bytes(), &unRes); err != nil || !unRes.Removed {
		t.Fatalf("unexpected uninstall JSON: %s (err=%v)", stdout.String(), err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, remotenode.AutostartMarkerFilename)); !os.IsNotExist(err) {
		t.Fatalf("expected autostart.json removed after uninstall, err=%v", err)
	}
	if len(recorded) != 3 {
		t.Fatalf("expected 3 launchctl calls (bootout+bootstrap+bootout), got %#v", recorded)
	}

	// Missing/unknown action exits 2; --help exits 0.
	for _, args := range [][]string{{"node", "autostart"}, {"node", "autostart", "bogus"}} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("%v exited %d, want 2", args, code)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"node", "autostart", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("node autostart --help exited %d, want 0", code)
	}
}
