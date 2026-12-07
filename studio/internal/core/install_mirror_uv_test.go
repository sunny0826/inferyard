package core

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type testWheel struct {
	name    string
	version string
	deps    []string
}

func (w testWheel) normName() string { return strings.ReplaceAll(strings.ToLower(w.name), "-", "_") }
func (w testWheel) slug() string     { return strings.ReplaceAll(strings.ToLower(w.name), "_", "-") }
func (w testWheel) filename() string {
	return fmt.Sprintf("%s-%s-py3-none-any.whl", w.normName(), w.version)
}

func buildTestWheelBytes(t *testing.T, w testWheel) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	distInfo := fmt.Sprintf("%s-%s.dist-info", w.normName(), w.version)
	var meta strings.Builder
	fmt.Fprintf(&meta, "Metadata-Version: 2.1\nName: %s\nVersion: %s\n", w.slug(), w.version)
	for _, dep := range w.deps {
		fmt.Fprintf(&meta, "Requires-Dist: %s\n", dep)
	}
	writeEntry := func(name, content string) {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	writeEntry(distInfo+"/METADATA", meta.String())
	writeEntry(distInfo+"/WHEEL", "Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n")
	writeEntry(distInfo+"/RECORD", "")
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func newLocalPyPIServer(t *testing.T, wheels []testWheel) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	byPkg := map[string][]string{}
	byFile := map[string][]byte{}
	for _, w := range wheels {
		fn := w.filename()
		byPkg[w.slug()] = append(byPkg[w.slug()], fn)
		byFile[fn] = buildTestWheelBytes(t, w)
	}
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/packages/") {
			fn := strings.TrimPrefix(r.URL.Path, "/packages/")
			blob, ok := byFile[fn]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(blob)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/simple/") {
			pkg := strings.Trim(strings.TrimPrefix(r.URL.Path, "/simple/"), "/")
			files, ok := byPkg[pkg]
			if !ok {
				http.NotFound(w, r)
				return
			}
			hits.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><html><body>")
			for _, fn := range files {
				fmt.Fprintf(w, `<a href="/packages/%s">%s</a>`, html.EscapeString(fn), html.EscapeString(fn))
			}
			fmt.Fprint(w, "</body></html>")
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func cleanUVTestEnv(t *testing.T) []string {
	t.Helper()
	cacheDir := filepath.Join(t.TempDir(), "uv-cache")
	var env []string
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.HasPrefix(upper, "UV_") || strings.HasSuffix(upper, "_PROXY") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "UV_CACHE_DIR="+cacheDir, "NO_PROXY=127.0.0.1,localhost")
}

func miseDisablesTool(tool string) bool {
	for item := range strings.SplitSeq(os.Getenv("MISE_DISABLE_TOOLS"), ",") {
		if strings.EqualFold(strings.TrimSpace(item), tool) {
			return true
		}
	}
	return false
}

func TestInstallMirrorRealUVFallsBackToPyPIWhenMirrorLags(t *testing.T) {
	if miseDisablesTool("uv") {
		t.Skip("uv disabled via MISE_DISABLE_TOOLS")
	}
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("uv binary required on PATH in CI: %v", err)
		}
		t.Skip("uv binary not found on PATH")
	}

	laggingMirror, mirrorHits := newLocalPyPIServer(t, []testWheel{
		{name: "demo-cli", version: "0.0.41", deps: []string{"demo-dep>=1.0.0"}},
		{name: "demo-dep", version: "1.0.0"},
	})
	officialPyPI, _ := newLocalPyPIServer(t, []testWheel{
		{name: "demo-cli", version: "0.0.41", deps: []string{"demo-dep>=1.0.0"}},
		{name: "demo-cli", version: "0.0.42", deps: []string{"demo-dep>=1.0.0"}},
		{name: "demo-dep", version: "1.0.0"},
		{name: "demo-dep", version: "1.0.1"},
	})

	cfgPath := filepath.Join(t.TempDir(), "uv.toml")
	cfg := fmt.Sprintf("[[index]]\nurl = %q\ndefault = true\n", officialPyPI.URL+"/simple/")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatalf("write uv.toml: %v", err)
	}

	env := applyInstallMirrorEnvWithIndex(
		cleanUVTestEnv(t),
		DownloadSourceModelScope,
		"",
		laggingMirror.URL+"/simple/",
	)
	cmd := exec.Command(uvPath, "pip", "compile", "--config-file", cfgPath, "--no-cache", "--python-version", "3.15", "-")
	cmd.Env = env
	cmd.Stdin = strings.NewReader("demo-cli==0.0.42\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real uv failed to fall back from lagging mirror to official index: %v\n%s", err, string(out))
	}
	resolved := string(out)
	if !strings.Contains(resolved, "demo-cli==0.0.42") {
		t.Fatalf("expected demo-cli==0.0.42 from official fallback index, got:\n%s", resolved)
	}
	if !strings.Contains(resolved, "demo-dep==1.0.0") {
		t.Fatalf("expected demo-dep==1.0.0 prioritized from CN mirror over official 1.0.1, got:\n%s", resolved)
	}
	if mirrorHits.Load() < 2 {
		t.Fatalf("expected lagging mirror queried for demo-cli and demo-dep, got %d hits", mirrorHits.Load())
	}
}
