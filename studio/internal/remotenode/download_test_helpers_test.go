package remotenode

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/internal/provisioning"
	"inferyard/studio/internal/remote"
)

const (
	fakeUVHelperEnv = "INFERYARD_REMOTENODE_FAKE_UV_HELPER"
	fakeUVModeEnv   = "INFERYARD_REMOTENODE_FAKE_UV_MODE"
)

func runFakeUVHelperProcess() {
	if len(os.Args) < 3 {
		os.Exit(2)
	}
	if os.Args[1] == "venv" {
		venvDir := os.Args[len(os.Args)-1]
		pyPath := filepath.Join(venvDir, "bin", "python3")
		if runtime.GOOS == "windows" {
			pyPath = filepath.Join(venvDir, "Scripts", "python.exe")
		}
		if err := os.MkdirAll(filepath.Dir(pyPath), 0o755); err != nil {
			os.Exit(3)
		}
		if err := os.WriteFile(pyPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			os.Exit(4)
		}
		_ = os.WriteFile(filepath.Join(venvDir, "pyvenv.cfg"), []byte("version = 3.12.7\n"), 0o644)
		os.Exit(0)
	}
	if os.Args[1] == "pip" && os.Args[2] == "install" {
		if os.Getenv(fakeUVModeEnv) == "fail" {
			_, _ = fmt.Fprintln(os.Stderr, "Using CPython 3.12.8")
			_, _ = fmt.Fprintln(os.Stderr, "  × No solution found for vllm==99.0.0")
			os.Exit(1)
		}
		upgrade := slices.Contains(os.Args, "--upgrade")
		pyIdx := slices.Index(os.Args, "--python")
		if pyIdx < 0 || pyIdx+1 >= len(os.Args) {
			os.Exit(5)
		}
		venvDir := filepath.Dir(filepath.Dir(os.Args[pyIdx+1]))
		siteDir := filepath.Join(venvDir, "lib", "python3.12", "site-packages")
		if runtime.GOOS == "windows" {
			siteDir = filepath.Join(venvDir, "Lib", "site-packages")
		}
		if entries, err := os.ReadDir(siteDir); err == nil {
			for _, ent := range entries {
				if strings.HasPrefix(ent.Name(), "vllm-") && strings.HasSuffix(ent.Name(), ".dist-info") {
					_ = os.RemoveAll(filepath.Join(siteDir, ent.Name()))
				}
			}
		}
		ver := "0.31.0"
		if upgrade {
			ver = "0.32.0"
		}
		distDir := filepath.Join(siteDir, "vllm-"+ver+".dist-info")
		if err := os.MkdirAll(distDir, 0o755); err != nil {
			os.Exit(6)
		}
		meta := fmt.Sprintf("Metadata-Version: 2.1\nName: vllm\nVersion: %s\n", ver)
		if err := os.WriteFile(filepath.Join(distDir, "METADATA"), []byte(meta), 0o644); err != nil {
			os.Exit(7)
		}
		os.Exit(0)
	}
	os.Exit(9)
}

type testRewriteHostRT struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *testRewriteHostRT) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = rt.target.Scheme
	cloned.URL.Host = rt.target.Host
	cloned.Host = rt.target.Host
	return rt.base.RoundTrip(cloned)
}

func newMockProvisioningClient(t *testing.T, srv *httptest.Server) *provisioning.HTTPClient {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := provisioning.NewHTTPClientWithTransport("", 15*time.Second, &testRewriteHostRT{
		target: u,
		base:   srv.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func makeTestEngineTarGz(t *testing.T, binaryName string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name:     "bin/" + binaryName,
		Typeflag: tar.TypeReg,
		Mode:     0o755,
		Size:     int64(len(body)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func isolatePureGoNoPythonEnv(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", "")
	t.Setenv("INFERYARD_PYTHON", "")
}

type downloadEventRecorder struct {
	mu      sync.Mutex
	records []DownloadRecord
	notify  chan DownloadRecord
}

func newDownloadEventRecorder() *downloadEventRecorder {
	return &downloadEventRecorder{notify: make(chan DownloadRecord, 128)}
}

func (r *downloadEventRecorder) handle(frame remote.ControlV2Frame) {
	if frame.Type != remote.ControlV2FrameEvent || frame.Event != remote.EventDownloadUpdated {
		return
	}
	var payload struct {
		Download DownloadRecord `json:"download"`
	}
	if json.Unmarshal(frame.Data, &payload) != nil {
		return
	}
	r.mu.Lock()
	r.records = append(r.records, payload.Download)
	r.mu.Unlock()
	select {
	case r.notify <- payload.Download:
	default:
	}
}

func (r *downloadEventRecorder) waitFinished(t *testing.T, taskID string) DownloadRecord {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		r.mu.Lock()
		for _, rec := range r.records {
			if rec.TaskID == taskID && rec.FinishedAt != nil {
				r.mu.Unlock()
				return rec
			}
		}
		r.mu.Unlock()
		select {
		case rec := <-r.notify:
			if rec.TaskID == taskID && rec.FinishedAt != nil {
				return rec
			}
		case <-deadline:
			t.Fatalf("timed out waiting for task %s to finish", taskID)
		}
	}
}

func (r *downloadEventRecorder) eventsFor(taskID string) []DownloadRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []DownloadRecord
	for _, rec := range r.records {
		if rec.TaskID == taskID {
			out = append(out, rec)
		}
	}
	return out
}
