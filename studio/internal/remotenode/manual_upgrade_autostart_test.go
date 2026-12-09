package remotenode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

func TestAutostartInstallReplacesRunningLinuxService(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("linux autostart replacement test requires POSIX paths")
	}

	t.Run("systemd_enable_and_restart", func(t *testing.T) {
		root := evalSymlinksOrClean(t.TempDir())
		stateDir, sdDir := filepath.Join(root, "state"), filepath.Join(root, "systemd")
		var calls [][]string
		mgr := &AutostartManager{
			StateDir:    stateDir,
			GOOS:        "linux",
			Directories: map[string]string{"systemd": sdDir},
			Runner: func(_ context.Context, argv []string) ([]byte, error) {
				calls = append(calls, slices.Clone(argv))
				return nil, nil
			},
		}
		wantCalls := [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", SystemdUnitFilename},
			{"systemctl", "--user", "restart", SystemdUnitFilename},
		}
		v1Cmd := []string{"/opt/inferyard/1.2.3/inferyardd", "node", "connect", "--state-dir", stateDir}
		res, err := mgr.Install(context.Background(), AutostartInstallOptions{Activate: true, Command: v1Cmd})
		if err != nil || res.Mode != "systemd_user" || !equalCommandSlices(calls, wantCalls) {
			t.Fatalf("initial systemd Install = (%+v, %v), calls=%#v", res, err, calls)
		}

		calls = nil
		v2Cmd := []string{"/opt/inferyard/1.2.4/inferyardd", "node", "connect", "--state-dir", stateDir}
		if _, err := mgr.Install(context.Background(), AutostartInstallOptions{Activate: true, Command: v2Cmd}); err != nil || !equalCommandSlices(calls, wantCalls) {
			t.Fatalf("upgrade systemd Install err=%v calls=%#v want=%#v", err, calls, wantCalls)
		}
		if body, err := os.ReadFile(res.Path); err != nil || !strings.Contains(string(body), "/opt/inferyard/1.2.4/inferyardd") {
			t.Fatalf("unit file not updated to 1.2.4: err=%v body=%s", err, string(body))
		}
	})

	t.Run("fallback_stops_verified_pid_only", func(t *testing.T) {
		root := evalSymlinksOrClean(t.TempDir())
		stateDir, fbDir := filepath.Join(root, "state"), filepath.Join(root, "fallback")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		pidPath := filepath.Join(stateDir, AgentPIDFilename)
		cmdV2 := []string{"/opt/inferyard/1.2.4/inferyardd", "node", "connect", "--state-dir", stateDir}

		// Verified JSON agent.pid is terminated BEFORE start-agent.sh runs.
		oldProc := startStandaloneEchoProc(t)
		if err := writeAtomicPrivateJSON(pidPath, proctree.Identity{PID: oldProc.pid, StartTicks: oldProc.startTicks}); err != nil {
			t.Fatal(err)
		}
		ranScript := false
		mgr := &AutostartManager{
			StateDir:    stateDir,
			GOOS:        "linux",
			Directories: map[string]string{"fallback": fbDir},
			Runner: func(_ context.Context, _ []string) ([]byte, error) {
				ranScript = true
				if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("agent.pid still existed before fallback script ran: err=%v", err)
				}
				if oldProc.isAlive() {
					t.Errorf("verified old agent pid=%d still alive before fallback script ran", oldProc.pid)
				}
				return nil, nil
			},
		}
		res, err := mgr.Install(context.Background(), AutostartInstallOptions{Activate: true, Command: cmdV2})
		if err != nil || res.Mode != "background_script" || !ranScript {
			t.Fatalf("fallback Install = (%+v, %v), ranScript=%v", res, err, ranScript)
		}

		// Legacy plain-int agent.pid is deleted WITHOUT killing unrelated process.
		plainProc := startStandaloneEchoProc(t)
		if err := os.WriteFile(pidPath, []byte(strconv.FormatInt(plainProc.pid, 10)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mgr.Runner = func(_ context.Context, _ []string) ([]byte, error) { return nil, nil }
		if _, err := mgr.Install(context.Background(), AutostartInstallOptions{Activate: true, Command: cmdV2}); err != nil {
			t.Fatalf("fallback Install(plain pid): %v", err)
		}
		if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected legacy plain agent.pid removed, err=%v", err)
		}
		assertProcStillAlive(t, plainProc, "fallback install with legacy plain-int agent.pid")
	})
}

func TestManualUpgradeRefreshesAutostartAndForeground(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX manual upgrade autostart E2E test runs on darwin/linux")
	}

	buildRoot := evalSymlinksOrClean(t.TempDir())
	bin123Src := filepath.Join(buildRoot, "inferyardd-1.2.3")
	bin124Src := filepath.Join(buildRoot, "inferyardd-1.2.4")
	buildRealInferyarddForTest(t, bin123Src, "1.2.3")
	buildRealInferyarddForTest(t, bin124Src, "1.2.4")

	fixturesDir := filepath.Join(buildRoot, "fixtures")
	if err := os.MkdirAll(fixturesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	asset124 := officialInferyarddAssetName("1.2.4", runtime.GOOS, runtime.GOARCH)
	bin124Bytes, err := os.ReadFile(bin124Src)
	if err != nil {
		t.Fatal(err)
	}
	sum124 := sha256.Sum256(bin124Bytes)
	if err := os.WriteFile(filepath.Join(fixturesDir, asset124), bin124Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	sumsLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum124[:]), asset124)
	if err := os.WriteFile(filepath.Join(fixturesDir, "SHA256SUMS"), []byte(sumsLine), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("autostart_managed_node", func(t *testing.T) {
		root := evalSymlinksOrClean(t.TempDir())
		fakeHome, stateDir, stubBin := filepath.Join(root, "home"), filepath.Join(root, "node-state"), filepath.Join(root, "stub-bin")
		for _, dir := range []string{fakeHome, stateDir, stubBin} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeStubCurlScript(t, stubBin, fixturesDir)
		h := startPairedHubInStateDir(t, stateDir)

		bin123 := filepath.Join(stateDir, "runtime", "1.2.3", "inferyardd")
		bin123Bytes, err := os.ReadFile(bin123Src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(bin123), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin123, bin123Bytes, 0o700); err != nil {
			t.Fatal(err)
		}

		launchdPIDFile := filepath.Join(root, "launchd.pid")
		launchdLogFile := filepath.Join(root, "launchctl.log")
		if runtime.GOOS == "darwin" {
			writeStubLaunchctlScript(t, stubBin, launchdPIDFile, launchdLogFile, filepath.Join(root, "launchd-agent.log"))
			t.Cleanup(func() { stopPIDFileProcess(launchdPIDFile, stateDir) })
		} else {
			if err := os.WriteFile(filepath.Join(stubBin, "systemctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { stopBackgroundAgentPID(context.Background(), stateDir) })
		}

		env := []string{"HOME=" + fakeHome, "PATH=" + stubBin + ":/usr/bin:/bin"}

		// 1. Install autostart with 1.2.3; confirm manifest points to 1.2.3 and 1.2.3 connects.
		install123 := exec.Command(bin123, "node", "autostart", "install", "--state-dir", stateDir)
		install123.Env = env
		if out, err := install123.CombinedOutput(); err != nil {
			t.Fatalf("1.2.3 node autostart install failed: %v\n%s", err, string(out))
		}
		var marker AutostartResult
		if raw, err := os.ReadFile(filepath.Join(stateDir, AutostartMarkerFilename)); err != nil || json.Unmarshal(raw, &marker) != nil {
			t.Fatalf("read autostart.json after 1.2.3 install: err=%v marker=%+v", err, marker)
		}
		if raw, err := os.ReadFile(marker.Path); err != nil || !strings.Contains(string(raw), bin123) {
			t.Fatalf("initial manifest must point to 1.2.3 (%q): err=%v\n%s", bin123, err, string(raw))
		}
		waitForControlV2PeerVersion(t, h.hub, h.nodeID, "1.2.3", 10*time.Second)

		// 2. Run ManualUpgradeCommandUnix("1.2.4", stateDir, true) verbatim.
		manualCmd := remote.ManualUpgradeCommandUnix("1.2.4", stateDir, true)
		if strings.ContainsAny(manualCmd, "\r\n") {
			t.Fatalf("manual upgrade command must be single-line: %q", manualCmd)
		}
		runUpgrade := exec.Command("sh", "-c", manualCmd)
		runUpgrade.Env = env
		if out, err := runUpgrade.CombinedOutput(); err != nil {
			t.Fatalf("ManualUpgradeCommandUnix failed: %v\n%s", err, string(out))
		}
		waitForControlV2PeerVersion(t, h.hub, h.nodeID, "1.2.4", 10*time.Second)

		wantBin124 := filepath.Join(stateDir, "runtime", "1.2.4", "inferyardd")
		manifestAfter, err := os.ReadFile(marker.Path)
		if err != nil || !strings.Contains(string(manifestAfter), wantBin124) || strings.Contains(string(manifestAfter), "1.2.3") {
			t.Fatalf("upgraded manifest must point to 1.2.4 (%q): err=%v\n%s", wantBin124, err, string(manifestAfter))
		}
		if runtime.GOOS == "darwin" {
			logRaw, _ := os.ReadFile(launchdLogFile)
			if strings.Count(string(logRaw), "bootout ") < 2 || strings.Count(string(logRaw), "bootstrap ") < 2 {
				t.Fatalf("expected bootout+bootstrap for install and upgrade, got:\n%s", string(logRaw))
			}
		}

		// 3. Stop running 1.2.4 process and re-execute saved manifest verbatim to prove reboot persistence.
		if runtime.GOOS == "darwin" {
			stopPIDFileProcess(launchdPIDFile, stateDir)
		} else {
			stopBackgroundAgentPID(context.Background(), stateDir)
		}
		waitForPeerDisconnected(t, h.hub, h.nodeID, 5*time.Second)

		if runtime.GOOS == "darwin" {
			progArgs, err := parsePlistProgramArguments(manifestAfter)
			if err != nil || len(progArgs) == 0 || progArgs[0] != wantBin124 {
				t.Fatalf("parsed plist ProgramArguments = %v (err=%v), want bin %q", progArgs, err, wantBin124)
			}
			startDetachedTestProcess(t, stateDir, env, progArgs[0], progArgs[1:]...)
		} else {
			rerun := exec.Command(marker.Path)
			rerun.Env = env
			if out, err := rerun.CombinedOutput(); err != nil {
				t.Fatalf("re-running saved fallback script failed: %v\n%s", err, string(out))
			}
		}
		waitForControlV2PeerVersion(t, h.hub, h.nodeID, "1.2.4", 10*time.Second)
	})

	t.Run("foreground_node_without_autostart", func(t *testing.T) {
		root := evalSymlinksOrClean(t.TempDir())
		fakeHome, stateDir, stubBin := filepath.Join(root, "home"), filepath.Join(root, "fg-state"), filepath.Join(root, "stub-bin")
		for _, dir := range []string{fakeHome, stateDir, stubBin} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeStubCurlScript(t, stubBin, fixturesDir)
		h := startPairedHubInStateDir(t, stateDir)

		env := []string{"HOME=" + fakeHome, "PATH=" + stubBin + ":/usr/bin:/bin"}
		manualCmd := remote.ManualUpgradeCommandUnix("1.2.4", stateDir, true)
		startDetachedTestProcess(t, stateDir, env, "sh", "-c", manualCmd)

		waitForControlV2PeerVersion(t, h.hub, h.nodeID, "1.2.4", 10*time.Second)
		if _, err := os.Lstat(filepath.Join(stateDir, AutostartMarkerFilename)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("foreground manual upgrade must NOT create autostart.json, err=%v", err)
		}
		if runtime.GOOS == "darwin" {
			plistPath := filepath.Join(fakeHome, "Library", "LaunchAgents", LaunchAgentFilename)
			if _, err := os.Lstat(plistPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("foreground manual upgrade must NOT create LaunchAgent plist, err=%v", err)
			}
		}
	})
}

func evalSymlinksOrClean(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

func equalCommandSlices(got, want [][]string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if !slices.Equal(got[i], want[i]) {
			return false
		}
	}
	return true
}

func buildRealInferyarddForTest(t *testing.T, outPath, version string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+version, "-o", outPath, "./cmd/inferyardd")
	cmd.Dir = filepath.Clean(filepath.Join("..", ".."))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build inferyardd %s failed: %v\n%s", version, err, string(out))
	}
}

func startPairedHubInStateDir(t *testing.T, stateDir string) *pairedHubHarness {
	t.Helper()
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir: t.TempDir(), ListenAddr: "127.0.0.1:0",
		TunnelPortMin: 18300, TunnelPortMax: 18399, CandidateHosts: []string{"127.0.0.1"},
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
	paired := pairNodeIntoStateDir(t, hub, events, stateDir)
	paired.events = events
	return paired
}

func writeStubCurlScript(t *testing.T, stubBin, fixturesDir string) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nout=\"\"; url=\"\"\n"+
		"while [ \"$#\" -gt 0 ]; do case \"$1\" in -o|--output) out=\"$2\"; shift 2 ;; -*) shift ;; *) url=\"$1\"; shift ;; esac; done\n"+
		"cp %s/\"${url##*/}\" \"$out\"\n", posixShellQuote(fixturesDir))
	if err := os.WriteFile(filepath.Join(stubBin, "curl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeStubLaunchctlScript(t *testing.T, stubBin, pidFile, logFile, agentOutLog string) {
	t.Helper()
	script := fmt.Sprintf(`#!/bin/sh
set -eu
PIDFILE=%s; LOGFILE=%s; OUTLOG=%s
printf '%%s\n' "$*" >> "$LOGFILE"
stop_prev() {
  if [ -f "$PIDFILE" ]; then
    old=$(cat "$PIDFILE" 2>/dev/null || true)
    if [ -n "$old" ]; then
      kill "$old" 2>/dev/null || true
      i=0; while [ "$i" -lt 40 ] && kill -0 "$old" 2>/dev/null; do sleep 0.05; i=$((i + 1)); done
      kill -9 "$old" 2>/dev/null || true
    fi
    rm -f "$PIDFILE"
  fi
}
case "${1:-}" in
  bootout) stop_prev; exit 0 ;;
  bootstrap)
    stop_prev; plist="$3"; in_arr=0; set --
    while IFS= read -r line; do
      case "$line" in
        *"<array>"*) in_arr=1 ;;
        *"</array>"*) in_arr=0 ;;
        *"<string>"*"</string>"*)
          if [ "$in_arr" = "1" ]; then val=${line#*<string>}; set -- "$@" "${val%%</string>*}"; fi ;;
      esac
    done < "$plist"
    "$@" </dev/null >> "$OUTLOG" 2>&1 &
    echo "$!" > "$PIDFILE"; exit 0 ;;
esac
`, posixShellQuote(pidFile), posixShellQuote(logFile), posixShellQuote(agentOutLog))
	if err := os.WriteFile(filepath.Join(stubBin, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func stopPIDFileProcess(pidFile, stateDir string) {
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err == nil && pid > 1 {
		if ticks, tickErr := proctree.StartTicks(pid); tickErr == nil && ticks > 0 {
			store := NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir})
			_ = store.terminateVerifiedProcess(context.Background(), pid, ticks, 3*time.Second)
		} else {
			_ = proctree.SignalPID(pid, os.Kill)
		}
	}
	_ = os.Remove(pidFile)
}

func startDetachedTestProcess(t *testing.T, stateDir string, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = env
	configureDetachedUpgradeCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", name, err)
	}
	pid := int64(cmd.Process.Pid)
	ticks, _ := proctree.StartTicks(pid)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		if ticks > 0 {
			store := NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir})
			_ = store.terminateVerifiedProcess(context.Background(), pid, ticks, 3*time.Second)
		} else {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})
}

func waitForControlV2PeerVersion(t *testing.T, hub remote.Hub, nodeID, wantVersion string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if peer, ok := hub.Peer(nodeID); ok && peer.Connected() {
			if v2, isV2 := peer.(remote.ControlV2Peer); isV2 &&
				v2.ProtocolVersion() == remote.ProtocolVersionV2 &&
				v2.Info().CLIVersion == wantVersion {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for Control v2 peer %s with CLIVersion=%q", nodeID, wantVersion)
}

func waitForPeerDisconnected(t *testing.T, hub remote.Hub, nodeID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if peer, ok := hub.Peer(nodeID); !ok || !peer.Connected() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for peer %s to disconnect", nodeID)
}

func parsePlistProgramArguments(raw []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	expectArray, inArray := false, false
	var args []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return args, nil
		}
		if err != nil {
			return nil, err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "key":
				var key string
				if err := dec.DecodeElement(&key, &el); err != nil {
					return nil, err
				}
				expectArray = key == "ProgramArguments"
			case "array":
				if expectArray {
					inArray, expectArray = true, false
				}
			case "string":
				if inArray {
					var val string
					if err := dec.DecodeElement(&val, &el); err != nil {
						return nil, err
					}
					args = append(args, val)
				}
			}
		case xml.EndElement:
			if el.Name.Local == "array" && inArray {
				return args, nil
			}
		}
	}
}
