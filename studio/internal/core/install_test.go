package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core/sysproxy"
	"inferyard/studio/internal/inferyard"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

func installCLIForTest(s *Service, ctx context.Context, onStatus func(string)) (string, *ApiError) {
	s.cliInstallMu.Lock()
	defer s.cliInstallMu.Unlock()
	var onProgress func(installProgress)
	if onStatus != nil {
		onProgress = func(p installProgress) {
			if p.Message != "" {
				onStatus(p.Message)
			}
		}
	}
	path, apiErr := s.installCLILocked(ctx, onProgress)
	if apiErr == nil {
		s.finishDirectCLIInstall(ctx)
	}
	return path, apiErr
}

func fakeCLIFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), cliBinaryName())
	mustWriteFile(t, p, []byte("#!/bin/sh\n"), 0o755)
	return p
}

func httpBody(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func stubInstall(t *testing.T) {
	t.Helper()
	look, stat, httpDo, cmdOut := installLookPath, installStat, installHTTPDo, installCommandOutput
	retryDelays := autoEnvRetryDelays
	autoEnvRetryDelays = nil
	t.Cleanup(func() {
		installLookPath, installStat, installHTTPDo, installCommandOutput = look, stat, httpDo, cmdOut
		autoEnvRetryDelays = retryDelays
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func stubFakeUV(t *testing.T, onCmd func(path string, args ...string) ([]byte, error)) {
	t.Helper()
	stubInstall(t)
	installLookPath = func(name string) (string, error) {
		if name == uvBinaryName() {
			return "/opt/uv/uv", nil
		}
		return "", errors.New("not found")
	}
	installStat = func(p string) (os.FileInfo, error) {
		if p == "/opt/uv/uv" {
			return fakeInfo{}, nil
		}
		return os.Stat(p)
	}
	installCommandOutput = func(_ context.Context, path string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "--version" {
			return []byte("uv " + uvRelease + "\n"), nil
		}
		return onCmd(path, args...)
	}
}

func installService(t *testing.T, exec Executor) *Service {
	t.Helper()
	return newTestService(t, Options{Execute: exec})
}

type fakeInfo struct{}

func (fakeInfo) Name() string       { return "fake" }
func (fakeInfo) Size() int64        { return 1 }
func (fakeInfo) Mode() os.FileMode  { return 0o755 }
func (fakeInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (fakeInfo) IsDir() bool        { return false }
func (fakeInfo) Sys() any           { return nil }

func TestInstallCLIReusesCompatibleAndUpgradesOutdated(t *testing.T) {
	cliVerExec := func(vers map[string]string, fallbackCode int, fallbackErr error) Executor {
		return func(_ context.Context, p string, args ...string) (inferyard.Execution, error) {
			if len(args) > 0 && args[0] == "--version" {
				if v, ok := vers[p]; ok {
					return inferyard.Execution{ExitCode: 0, Stdout: []byte("inferyard " + v + " source=release\n")}, nil
				}
			}
			return inferyard.Execution{ExitCode: fallbackCode}, fallbackErr
		}
	}

	t.Run("reuse compatible without uv", func(t *testing.T) {
		stubInstall(t)
		compatible := fakeCLIFile(t)
		installLookPath = func(string) (string, error) { return "", errors.New("not found") }
		installStat = os.Stat
		installCommandOutput = func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("uv must not run when compatible CLI is present")
			return nil, nil
		}
		withHubVersion(t, "0.0.9")
		s := installService(t, cliVerExec(map[string]string{compatible: "0.0.9"}, 0, errors.New("unexpected")))
		s.settings.InferyardPath = ptr(compatible)
		got, e := installCLIForTest(s, context.Background(), nil)
		mustAPI(t, e)
		if got != compatible {
			t.Fatalf("got %q, want %q", got, compatible)
		}
	})

	t.Run("upgrade outdated existing CLI", func(t *testing.T) {
		oldCLI, binDir := fakeCLIFile(t), t.TempDir()
		installed := filepath.Join(binDir, cliBinaryName())
		var calls [][]string
		stubFakeUV(t, func(path string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{path}, args...))
			if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
				mustWriteFile(t, installed, []byte("new-bin"), 0o755)
				return []byte("Upgraded"), nil
			}
			if len(args) >= 2 && args[0] == "tool" && args[1] == "dir" {
				return []byte(binDir + "\n"), nil
			}
			return nil, errors.New("unexpected command")
		})
		withHubVersion(t, "0.0.9")
		s := installService(t, cliVerExec(map[string]string{oldCLI: "0.0.3", installed: "0.0.9"}, 0, errors.New("unexpected")))
		s.settings.InferyardPath = ptr(oldCLI)

		var statuses []string
		got, e := installCLIForTest(s, context.Background(), func(msg string) { statuses = append(statuses, msg) })
		mustAPI(t, e)
		if got != installed {
			t.Fatalf("got %q, want %q", got, installed)
		}
		if len(calls) < 2 || !strings.Contains(strings.Join(calls[0], " "), "--color never --upgrade --force") || !strings.Contains(strings.Join(calls[0], " "), "inferyard==0.0.9") {
			t.Fatalf("expected uv tool install --color never --upgrade --force inferyard==0.0.9, got %+v", calls)
		}
		if !strings.Contains(strings.Join(calls[1], " "), "tool dir --color never --bin") {
			t.Fatalf("expected uv tool dir --color never --bin, got %+v", calls[1])
		}
		if len(statuses) == 0 || !strings.Contains(statuses[0], "0.0.9") {
			t.Fatalf("expected upgrade status message mentioning target version, got %+v", statuses)
		}
		if textOf(s.Settings().Settings.InferyardPath) != installed {
			t.Fatalf("settings inferyard_path = %q, want %q", textOf(s.Settings().Settings.InferyardPath), installed)
		}
		if r := s.Readiness(); r.CLI.Status != "ok" || str(r.CLI.Version) != "0.0.9" {
			t.Fatalf("Readiness.CLI = %+v, want ok 0.0.9", r.CLI)
		}
	})

	for _, tc := range []struct {
		name, postVer, wantErr string
		withBroken             bool
	}{
		{"do not reuse broken existing CLI", "0.0.9", "", true},
		{"reject post-install still outdated CLI", "0.0.3", "cli_outdated", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binDir := t.TempDir()
			installed := filepath.Join(binDir, cliBinaryName())
			stubFakeUV(t, func(_ string, args ...string) ([]byte, error) {
				if len(args) >= 2 && args[0] == "tool" && args[1] == "install" {
					mustWriteFile(t, installed, []byte("bin"), 0o755)
					return []byte("Installed"), nil
				}
				return []byte(binDir + "\n"), nil
			})
			withHubVersion(t, "0.0.9")
			fallbackCode, fallbackErr := 0, errors.New("not found")
			if tc.withBroken {
				fallbackCode, fallbackErr = 1, nil
			}
			s := installService(t, cliVerExec(map[string]string{installed: tc.postVer}, fallbackCode, fallbackErr))
			if tc.withBroken {
				broken := filepath.Join(t.TempDir(), cliBinaryName())
				mustWriteFile(t, broken, []byte("broken"), 0o644)
				s.settings.InferyardPath = ptr(broken)
			}
			got, e := installCLIForTest(s, context.Background(), nil)
			if tc.wantErr != "" {
				if e == nil || e.Code != tc.wantErr {
					t.Fatalf("expected %s, got %+v", tc.wantErr, e)
				}
				return
			}
			mustAPI(t, e)
			if got != installed {
				t.Fatalf("expected broken CLI not to be reused; got %q want %q", got, installed)
			}
		})
	}
}

func TestDownloadUVChecksumMismatch(t *testing.T) {
	stubInstall(t)
	installHTTPDo = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, ".sha256") {
			return httpBody(200, strings.Repeat("0", 64)+"  uv.tar.gz"), nil
		}
		return httpBody(200, "payload"), nil
	}).Do
	if _, e := downloadUV(context.Background(), t.TempDir()); e == nil || e.Code != "install_checksum_failed" {
		t.Fatalf("err = %+v", e)
	}
}

func TestStripInstallColorEnv(t *testing.T) {
	got := sysproxy.StripInstallColorEnv([]string{
		"PATH=/usr/bin", "FORCE_COLOR=1", "CLICOLOR_FORCE=1", "CLICOLOR=1", "UV_COLOR=always", "NO_COLOR=0", "HOME=/tmp/test",
	})
	env := map[string]string{}
	for _, entry := range got {
		if k, v, ok := strings.Cut(entry, "="); ok {
			env[k] = v
		}
	}
	for _, forbidden := range []string{"FORCE_COLOR", "CLICOLOR_FORCE", "CLICOLOR", "UV_COLOR"} {
		if _, exists := env[forbidden]; exists {
			t.Fatalf("expected %s to be stripped, got %v", forbidden, got)
		}
	}
	if env["NO_COLOR"] != "1" || env["PATH"] != "/usr/bin" || env["HOME"] != "/tmp/test" {
		t.Fatalf("unexpected env: %v", got)
	}
}

func TestRecoverAfterCLICompatibleInvalidatesInFlightRefreshAndUpdatesLocalNodeVersion(t *testing.T) {
	stubInstall(t)
	cliBin := fakeCLIFile(t)
	withHubVersion(t, "0.0.35")

	currentVer := "0.0.33"
	s := installService(t, func(_ context.Context, p string, args ...string) (inferyard.Execution, error) {
		if p == cliBin && len(args) > 0 && args[0] == "--version" {
			return inferyard.Execution{ExitCode: 0, Stdout: []byte("inferyard " + currentVer + " source=release\n")}, nil
		}
		return inferyard.Execution{ExitCode: 4}, nil
	})
	s.settings.InferyardPath = ptr(cliBin)

	if r := s.Readiness(); r.CLI.Status != "outdated" || str(r.CLI.Version) != "0.0.33" {
		t.Fatalf("expected initial outdated 0.0.33, got %+v", r.CLI)
	}
	if local := s.localNodeRecord(); local.CLIVersion != "0.0.33" {
		t.Fatalf("expected local node CLIVersion=0.0.33, got %q", local.CLIVersion)
	}

	s.mu.Lock()
	s.device.Refreshing, s.assets.AssetsRefreshing = true, true
	prevDevGen, prevAssetsGen := s.deviceGeneration, s.assetsGen
	s.mu.Unlock()

	currentVer = "0.0.35"
	s.recoverAfterCLICompatible(s.userSettings())

	s.mu.Lock()
	devGen, assetsGen := s.deviceGeneration, s.assetsGen
	devRefreshing, assetsRefreshing := s.device.Refreshing, s.assets.AssetsRefreshing
	s.mu.Unlock()

	if devGen <= prevDevGen || assetsGen <= prevAssetsGen || devRefreshing || assetsRefreshing {
		t.Fatalf("expected refresh generations bumped and flags cleared: dev=%d->%d(%v) assets=%d->%d(%v)",
			prevDevGen, devGen, devRefreshing, prevAssetsGen, assetsGen, assetsRefreshing)
	}
	if local := s.localNodeRecord(); local.CLIVersion != "0.0.35" {
		t.Fatalf("expected local node CLIVersion=0.0.35 after recovery, got %q", local.CLIVersion)
	}
}

func textOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
