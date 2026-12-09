package remotenode

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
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
)

func TestAutostartManifestsRenderAllPlatformsWithoutHostSideEffects(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "isolated-node")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	explicitCmd := []string{"/opt/inferyard/inferyardd", "node", "connect", "--state-dir", stateDir}

	// 1. macOS LaunchAgent plist.
	plistBytes, err := RenderLaunchAgentPlist(stateDir, explicitCmd)
	if err != nil {
		t.Fatalf("RenderLaunchAgentPlist: %v", err)
	}
	var xmlCheck any
	if err := xml.Unmarshal(plistBytes, &xmlCheck); err != nil {
		t.Fatalf("rendered plist is not valid XML: %v\n%s", err, string(plistBytes))
	}
	plistText := string(plistBytes)
	for _, want := range []string{"io.inferyard.agent", "/opt/inferyard/inferyardd", "connect", stateDir, "<true/>"} {
		if !strings.Contains(plistText, want) {
			t.Fatalf("plist missing %q:\n%s", want, plistText)
		}
	}

	macDir := filepath.Join(root, "launch-agents")
	macMgr := &AutostartManager{
		StateDir:    stateDir,
		GOOS:        "darwin",
		Directories: map[string]string{"launch_agents": macDir},
	}
	macRes, err := macMgr.Install(context.Background(), AutostartInstallOptions{Activate: false, Command: explicitCmd})
	if err != nil {
		t.Fatalf("mac Install(activate=false): %v", err)
	}
	if macRes.Mode != "launch_agent" || macRes.Path != filepath.Join(macDir, LaunchAgentFilename) {
		t.Fatalf("unexpected mac result: %+v", macRes)
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("plutil", "-lint", macRes.Path).CombinedOutput(); err != nil {
			t.Fatalf("plutil -lint failed: %v\n%s", err, string(out))
		}
	}

	// 2. Linux systemd unit + escaping + newline rejection.
	specialDir := filepath.Join(root, `dir with "quote" %pct\slash`)
	unit, err := RenderSystemdUnit(specialDir, []string{`/opt/my "bin"/inferyardd`, "node", "connect", "--state-dir", specialDir})
	if err != nil {
		t.Fatalf("RenderSystemdUnit: %v", err)
	}
	if !strings.Contains(unit, `\"quote\"`) || !strings.Contains(unit, `%%pct\\slash`) {
		t.Fatalf("systemd unit escaping failed:\n%s", unit)
	}
	for _, bad := range []string{"bad\nline", "bad\rline", "bad\x00nul"} {
		if _, err := RenderSystemdUnit(stateDir, []string{bad}); err == nil {
			t.Fatalf("RenderSystemdUnit must reject %q", bad)
		}
		if _, err := RenderSystemdUnit(bad, explicitCmd); err == nil {
			t.Fatalf("RenderSystemdUnit must reject bad WorkingDirectory %q", bad)
		}
	}

	sdDir := filepath.Join(root, "systemd")
	sdMgr := &AutostartManager{
		StateDir:    stateDir,
		GOOS:        "linux",
		Directories: map[string]string{"systemd": sdDir},
	}
	sdRes, err := sdMgr.Install(context.Background(), AutostartInstallOptions{Activate: false, Command: explicitCmd})
	if err != nil {
		t.Fatalf("systemd Install(activate=false): %v", err)
	}
	if sdRes.Mode != "systemd_user" || sdRes.Path != filepath.Join(sdDir, SystemdUnitFilename) {
		t.Fatalf("unexpected systemd result: %+v", sdRes)
	}
	sdBody, _ := os.ReadFile(sdRes.Path)
	if !strings.Contains(string(sdBody), `"/opt/inferyard/inferyardd" "node" "connect"`) {
		t.Fatalf("unexpected systemd unit body:\n%s", string(sdBody))
	}

	// 3. Linux fallback script + POSIX shell quoting.
	fbDir := filepath.Join(root, "fallback")
	fbMgr := &AutostartManager{
		StateDir:    stateDir,
		GOOS:        "linux",
		Directories: map[string]string{"fallback": fbDir},
	}
	fbRes, err := fbMgr.Install(context.Background(), AutostartInstallOptions{Activate: false, Command: explicitCmd})
	if err != nil {
		t.Fatalf("fallback Install(activate=false): %v", err)
	}
	if fbRes.Mode != "background_script" || fbRes.Path != filepath.Join(fbDir, FallbackScriptFilename) {
		t.Fatalf("unexpected fallback result: %+v", fbRes)
	}
	fbBody, _ := os.ReadFile(fbRes.Path)
	if !strings.HasPrefix(string(fbBody), "#!/bin/sh\n") || !strings.Contains(string(fbBody), "/opt/inferyard/inferyardd node connect --state-dir") {
		t.Fatalf("unexpected fallback script:\n%s", string(fbBody))
	}
	if runtime.GOOS != "windows" {
		if out, err := exec.Command("sh", "-n", fbRes.Path).CombinedOutput(); err != nil {
			t.Fatalf("sh -n fallback script failed: %v\n%s", err, string(out))
		}
	}

	// 4. Windows registry_run command + quoting + env override.
	t.Setenv(WindowsRunKeyEnvVar, `HKCU\Software\InferYardEnvTest`)
	if gotKey := WindowsRunKey(""); gotKey != `HKCU\Software\InferYardEnvTest` {
		t.Fatalf("WindowsRunKey env override = %q", gotKey)
	}
	winCmd, err := WindowsRunCommand(stateDir, `HKCU\Software\InferYardTest`, []string{`C:\Program Files\InferYard\inferyardd.exe`, "node", "connect", "--state-dir", `C:\Users\me\my dir\`})
	if err != nil {
		t.Fatalf("WindowsRunCommand: %v", err)
	}
	wantHead := []string{"reg", "add", `HKCU\Software\InferYardTest`, "/v", WindowsRunValue, "/t", "REG_SZ", "/d"}
	if !slices.Equal(winCmd[:8], wantHead) || winCmd[9] != "/f" {
		t.Fatalf("unexpected WindowsRunCommand: %#v", winCmd)
	}
	if !strings.Contains(winCmd[8], `"C:\Program Files\InferYard\inferyardd.exe" node connect --state-dir "C:\Users\me\my dir\\"`) {
		t.Fatalf("unexpected Windows cmdline quoting: %q", winCmd[8])
	}
	winMgr := &AutostartManager{
		StateDir:    stateDir,
		GOOS:        "windows",
		RegistryKey: `HKCU\Software\InferYardTest`,
	}
	winRes, err := winMgr.Install(context.Background(), AutostartInstallOptions{Activate: false, Command: explicitCmd})
	if err != nil {
		t.Fatalf("win Install(activate=false): %v", err)
	}
	if winRes.Mode != "registry_run" || winRes.Value != WindowsRunValue || len(winRes.Command) == 0 {
		t.Fatalf("unexpected win result: %+v", winRes)
	}
}

func TestAutostartActivateUninstallAndLinuxPIDCleanup(t *testing.T) {
	// 1. macOS activate + uninstall.
	t.Run("darwin", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		laDir := filepath.Join(t.TempDir(), "LaunchAgents")
		var calls [][]string
		uid := 502
		mgr := &AutostartManager{
			StateDir:    stateDir,
			GOOS:        "darwin",
			Directories: map[string]string{"launch_agents": laDir},
			UID:         &uid,
			Runner: func(_ context.Context, argv []string) ([]byte, error) {
				calls = append(calls, slices.Clone(argv))
				return nil, nil
			},
		}
		res, err := mgr.Install(context.Background(), AutostartInstallOptions{
			Activate: true,
			Command:  []string{"/bin/inferyardd", "node", "connect", "--state-dir", stateDir},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteAutostartMarker(stateDir, res); err != nil {
			t.Fatal(err)
		}
		if len(calls) != 2 || calls[0][1] != "bootout" || calls[1][1] != "bootstrap" {
			t.Fatalf("unexpected darwin install calls: %#v", calls)
		}
		unRes, err := mgr.Uninstall(context.Background(), true)
		if err != nil || !unRes.Removed {
			t.Fatalf("darwin Uninstall = (%+v, %v)", unRes, err)
		}
		if len(calls) != 3 || calls[2][1] != "bootout" {
			t.Fatalf("unexpected darwin uninstall calls: %#v", calls)
		}
		if _, err := os.Stat(res.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected plist removed, err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(stateDir, AutostartMarkerFilename)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected autostart.json removed, err=%v", err)
		}
	})

	// 2. Linux systemd fallback on non-explicit error + PID cleanup (JSON and plain int) + safety guards.
	t.Run("linux_fallback_and_pid_cleanup", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		xdgDir := filepath.Join(t.TempDir(), "xdg")
		t.Setenv("XDG_CONFIG_HOME", xdgDir)
		hasSD := true
		var calls [][]string
		mgr := &AutostartManager{
			StateDir:   stateDir,
			GOOS:       "linux",
			HasSystemd: &hasSD,
			Runner: func(_ context.Context, argv []string) ([]byte, error) {
				calls = append(calls, slices.Clone(argv))
				if argv[0] == "systemctl" {
					return nil, errors.New("user dbus unavailable")
				}
				return nil, nil
			},
		}
		res, err := mgr.Install(context.Background(), AutostartInstallOptions{
			Activate: true,
			Command:  []string{"/usr/bin/inferyardd", "node", "connect", "--state-dir", stateDir},
		})
		if err != nil {
			t.Fatalf("linux Install fallback failed: %v", err)
		}
		if res.Mode != "background_script" {
			t.Fatalf("expected fallback to background_script, got %+v", res)
		}
		if _, err := os.Stat(filepath.Join(xdgDir, "systemd", "user", SystemdUnitFilename)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed systemd unit must be removed before fallback, err=%v", err)
		}

		// Spawn a real helper subprocess and verify plain-integer agent.pid is terminated on Uninstall.
		procPlain := startStandaloneEchoProc(t)
		pidPath := filepath.Join(stateDir, AgentPIDFilename)
		if err := os.WriteFile(pidPath, []byte(strconv.FormatInt(procPlain.pid, 10)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Uninstall(context.Background(), true); err != nil {
			t.Fatalf("Uninstall(plain pid): %v", err)
		}
		select {
		case <-procPlain.exited:
		case <-time.After(4 * time.Second):
			t.Fatalf("expected plain-int agent.pid subprocess %d to be terminated", procPlain.pid)
		}
		if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected agent.pid removed, err=%v", err)
		}

		// Spawn another subprocess and verify JSON {"pid":..., "start_ticks":...} agent.pid is terminated.
		procJSON := startStandaloneEchoProc(t)
		if err := writeAtomicPrivateJSON(pidPath, proctree.Identity{PID: procJSON.pid, StartTicks: procJSON.startTicks}); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Uninstall(context.Background(), true); err != nil {
			t.Fatalf("Uninstall(json pid): %v", err)
		}
		select {
		case <-procJSON.exited:
		case <-time.After(4 * time.Second):
			t.Fatalf("expected JSON agent.pid subprocess %d to be terminated", procJSON.pid)
		}

		// Safety guard: PID <= 1 and os.Getpid() must never be targeted.
		for _, guardContent := range []string{"1\n", "0\n", fmt.Sprintf("%d\n", os.Getpid())} {
			_ = os.WriteFile(pidPath, []byte(guardContent), 0o600)
			if _, ok := readAgentPIDIdentity(pidPath, true); ok {
				t.Fatalf("readAgentPIDIdentity must refuse %q", guardContent)
			}
		}
	})

	// 3. Windows activate + NoSpawn + uninstall.
	t.Run("windows", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "win-state")
		var calls [][]string
		spawned := 0
		mgr := &AutostartManager{
			StateDir:    stateDir,
			GOOS:        "windows",
			RegistryKey: `HKCU\Software\InferYardWinTest`,
			Runner: func(_ context.Context, argv []string) ([]byte, error) {
				calls = append(calls, slices.Clone(argv))
				return nil, nil
			},
			Spawner: func(_ string, _ []string) (int, error) {
				spawned++
				return 4242, nil
			},
		}
		res, err := mgr.Install(context.Background(), AutostartInstallOptions{
			Activate: true,
			Command:  []string{`C:\inferyardd.exe`, "node", "connect", "--state-dir", stateDir},
		})
		if err != nil || spawned != 1 || res.PID == nil || *res.PID != 4242 {
			t.Fatalf("win Install = (%+v, %v), spawned=%d", res, err, spawned)
		}
		// NoSpawn suppresses spawner.
		resNoSpawn, err := mgr.Install(context.Background(), AutostartInstallOptions{
			Activate: true,
			NoSpawn:  true,
			Command:  []string{`C:\inferyardd.exe`, "node", "connect", "--state-dir", stateDir},
		})
		if err != nil || spawned != 1 || resNoSpawn.PID != nil {
			t.Fatalf("win Install(NoSpawn) = (%+v, %v), spawned=%d", resNoSpawn, err, spawned)
		}
		if _, err := mgr.Uninstall(context.Background(), true); err != nil {
			t.Fatalf("win Uninstall: %v", err)
		}
		last := calls[len(calls)-1]
		if !slices.Equal(last, []string{"reg", "delete", `HKCU\Software\InferYardWinTest`, "/v", WindowsRunValue, "/f"}) {
			t.Fatalf("unexpected reg delete command: %#v", last)
		}
	})
}

func TestUpgradeRefreshAutostartManifestPureGo(t *testing.T) {
	h := startPairedHubHarness(t)
	laDir := filepath.Join(t.TempDir(), "LaunchAgents")
	if err := WriteAutostartMarker(h.stateDir, AutostartResult{
		Mode: "launch_agent",
		Path: filepath.Join(laDir, LaunchAgentFilename),
	}); err != nil {
		t.Fatal(err)
	}

	// Ensure zero Python is available on PATH or env.
	t.Setenv("PATH", "")
	t.Setenv(pythonEnvVar, "")

	mgr := &AutostartManager{
		StateDir:    h.stateDir,
		GOOS:        "darwin",
		Directories: map[string]string{"launch_agents": laDir},
	}
	agent, err := NewAgent(AgentOptions{
		StateDir:                h.stateDir,
		UpgradeSkipUV:           false,
		AutostartRefreshManager: mgr,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	stagedBin := filepath.Join(h.stateDir, "runtime", "1.2.5", "inferyardd")
	agent.refreshAutostartManifestBestEffort(context.Background(), stagedBin)

	plistPath := filepath.Join(laDir, LaunchAgentFilename)
	rawPlist, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("expected refreshed plist written without Python: %v", err)
	}
	if !strings.Contains(string(rawPlist), stagedBin) {
		t.Fatalf("refreshed plist does not reference staged binary %q:\n%s", stagedBin, string(rawPlist))
	}
	rawMarker, err := os.ReadFile(filepath.Join(h.stateDir, AutostartMarkerFilename))
	if err != nil {
		t.Fatalf("read refreshed autostart.json: %v", err)
	}
	var marker AutostartResult
	if err := json.Unmarshal(rawMarker, &marker); err != nil || marker.Mode != "launch_agent" || marker.Path != plistPath {
		t.Fatalf("unexpected refreshed autostart.json: %s (err=%v)", string(rawMarker), err)
	}
}

func TestSupportedInferyarddTargetsCoversAllReleasePlatforms(t *testing.T) {
	want := [][2]string{
		{"darwin", "arm64"},
		{"darwin", "amd64"},
		{"linux", "amd64"},
		{"linux", "arm64"},
		{"windows", "amd64"},
	}
	if !slices.Equal(SupportedInferyarddTargets, want) {
		t.Fatalf("SupportedInferyarddTargets = %v, want %v", SupportedInferyarddTargets, want)
	}
}
