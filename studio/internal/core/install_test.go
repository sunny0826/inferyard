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
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

func httpBody(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func stubInstall(t *testing.T) {
	t.Helper()
	look, stat, httpDo, cmdOut := installLookPath, installStat, installHTTPDo, installCommandOutput
	t.Cleanup(func() {
		installLookPath, installStat, installHTTPDo, installCommandOutput = look, stat, httpDo, cmdOut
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

type fakeInfo struct{}

func (fakeInfo) Name() string       { return "fake" }
func (fakeInfo) Size() int64        { return 1 }
func (fakeInfo) Mode() os.FileMode  { return 0o755 }
func (fakeInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (fakeInfo) IsDir() bool        { return false }
func (fakeInfo) Sys() any           { return nil }

func TestFindCompatibleUVAndParseVersion(t *testing.T) {
	if ver, ok := parseUVVersion("uv 0.13.6+abc123\n"); !ok || ver.Major != 0 || ver.Minor != 13 || ver.Patch != 6 {
		t.Fatalf("parseUVVersion failed: ver=%+v ok=%v", ver, ok)
	}
	if _, ok := parseUVVersion("python 3.15.0"); ok {
		t.Fatal("expected non-uv binary output rejected")
	}

	stubInstall(t)
	toolsDir := t.TempDir()
	oldUV := filepath.Join(t.TempDir(), uvBinaryName())
	newUV := filepath.Join(toolsDir, uvBinaryName())
	mustWriteFile(t, oldUV, []byte("old"), 0o755)
	mustWriteFile(t, newUV, []byte("new"), 0o755)
	installLookPath = func(name string) (string, error) {
		if name == uvBinaryName() {
			return oldUV, nil
		}
		return "", errors.New("not found")
	}
	installStat = os.Stat
	installCommandOutput = func(_ context.Context, path string, _ ...string) ([]byte, error) {
		if path == oldUV {
			return []byte("uv 0.4.0\n"), nil
		}
		return []byte("uv " + uvRelease + "\n"), nil
	}
	if got := FindUV(toolsDir); got != oldUV {
		t.Fatalf("FindUV = %q, want %q", got, oldUV)
	}
	got, sawIncompat := findCompatibleUV(context.Background(), toolsDir)
	if got != newUV || !sawIncompat {
		t.Fatalf("findCompatibleUV = (%q, %v), want (%q, true)", got, sawIncompat, newUV)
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
