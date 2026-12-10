package provisioning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPerCallHFEndpointOverrideWithoutEnvMutation(t *testing.T) {
	t.Setenv("HF_ENDPOINT", "")
	rev := strings.Repeat("c", 40)
	ggufBody := bytes.Repeat([]byte("M"), 4096)
	configBody := []byte(`{"model_type":"qwen2"}`)
	tokBody := []byte(`{"version":"1.0"}`)
	weightsBody := bytes.Repeat([]byte("W"), 8192)
	sumHex := func(b []byte) string {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}

	var mu sync.Mutex
	var hitPaths []string
	recordHit := func(p string) {
		mu.Lock()
		hitPaths = append(hitPaths, p)
		mu.Unlock()
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordHit(r.Method + " " + r.URL.Path)
		switch r.URL.Path {
		case "/api/models/org/repo/revision/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": rev})
		case "/org/repo/resolve/" + rev + "/model.gguf":
			w.Header().Set("Content-Length", strconv.Itoa(len(ggufBody)))
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(ggufBody)
		case "/api/models/org/dirrepo/tree/" + rev:
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"type": "file", "path": "config.json", "size": len(configBody)},
				{"type": "file", "path": "tokenizer.json", "size": len(tokBody)},
				{"type": "file", "path": "model.safetensors", "size": len(weightsBody), "lfs": map[string]any{"oid": sumHex(weightsBody), "size": len(weightsBody)}},
			})
		case "/org/dirrepo/resolve/" + rev + "/config.json":
			w.Header().Set("Content-Length", strconv.Itoa(len(configBody)))
			_, _ = w.Write(configBody)
		case "/org/dirrepo/resolve/" + rev + "/tokenizer.json":
			w.Header().Set("Content-Length", strconv.Itoa(len(tokBody)))
			_, _ = w.Write(tokBody)
		case "/org/dirrepo/resolve/" + rev + "/model.safetensors":
			w.Header().Set("Content-Length", strconv.Itoa(len(weightsBody)))
			_, _ = w.Write(weightsBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewHTTPClientWithTransport("", 10*time.Second, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}

	// 1. ResolveModelURL honors per-call HFEndpoint without HF_ENDPOINT env.
	resolved, err := ResolveModelURL(context.Background(), ModelResolveOptions{
		URL: "https://huggingface.co/org/repo/blob/main/model.gguf", HFEndpoint: srv.URL, Client: client,
	})
	if err != nil {
		t.Fatalf("ResolveModelURL failed: %v", err)
	}
	if resolved["revision"] != rev || resolved["bytes"] != int64(len(ggufBody)) {
		t.Fatalf("unexpected resolve result: %+v", resolved)
	}
	wantDL := srv.URL + "/org/repo/resolve/" + rev + "/model.gguf"
	if resolved["download_url"] != wantDL {
		t.Fatalf("download_url = %v, want %q", resolved["download_url"], wantDL)
	}
	if os.Getenv("HF_ENDPOINT") != "" {
		t.Fatalf("expected HF_ENDPOINT env untouched, got %q", os.Getenv("HF_ENDPOINT"))
	}

	// 2. Single-file AcquireModel honors per-call HFEndpoint.
	fileOut := filepath.Join(t.TempDir(), "single")
	fileRes, err := AcquireModel(context.Background(), ModelAcquireOptions{
		Source: "https://huggingface.co/org/repo/blob/" + rev + "/model.gguf",
		OutDir: fileOut, HFEndpoint: srv.URL, RequirePinned: true, Client: client,
	})
	if err != nil {
		t.Fatalf("AcquireModel single file failed: %v", err)
	}
	if fileRes["sha256"] != sumHex(ggufBody) {
		t.Fatalf("single file sha256 mismatch: %+v", fileRes)
	}

	// 3. Directory AcquireModel honors per-call HFEndpoint for both tree listing and file fetches.
	dirOut := filepath.Join(t.TempDir(), "dir")
	dirRes, err := AcquireModel(context.Background(), ModelAcquireOptions{
		Source: "https://huggingface.co/org/dirrepo/tree/" + rev,
		OutDir: dirOut, Kind: "directory", HFEndpoint: srv.URL, RequirePinned: true, Client: client,
	})
	if err != nil {
		t.Fatalf("AcquireModel directory failed: %v", err)
	}
	if dirRes["kind"] != "directory" || dirRes["files"] != 3 {
		t.Fatalf("unexpected directory acquire result: %+v", dirRes)
	}
	mu.Lock()
	gotHits := strings.Join(hitPaths, "\n")
	mu.Unlock()
	for _, want := range []string{
		"GET /api/models/org/repo/revision/main",
		"HEAD /org/repo/resolve/" + rev + "/model.gguf",
		"GET /org/repo/resolve/" + rev + "/model.gguf",
		"GET /api/models/org/dirrepo/tree/" + rev,
		"GET /org/dirrepo/resolve/" + rev + "/model.safetensors",
	} {
		if !strings.Contains(gotHits, want) {
			t.Fatalf("expected mirror server hit %q, saw:\n%s", want, gotHits)
		}
	}
}

func TestCancellationVsTimeoutAcrossResolveAndTransfer(t *testing.T) {
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	defer close(release)

	hangSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer hangSrv.Close()
	client, err := NewHTTPClientWithTransport("", 10*time.Second, hangSrv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}

	// 1. ResolveModelURL cancelled -> raw context.Canceled (not PreparationError).
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	_, err = ResolveModelURL(cancelCtx, ModelResolveOptions{
		URL: "https://huggingface.co/org/repo/blob/main/model.gguf", HFEndpoint: hangSrv.URL, Client: client,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on ResolveModelURL cancel, got %T: %v", err, err)
	}
	var prep *PreparationError
	if errors.As(err, &prep) {
		t.Fatalf("ResolveModelURL cancel must not wrap into PreparationError, got %+v", prep)
	}

	// 2. ResolveModelURL deadline exceeded -> PreparationError(model_resolve_failed / network_timeout).
	timeoutCtx, cancelTimeout := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancelTimeout()
	_, err = ResolveModelURL(timeoutCtx, ModelResolveOptions{
		URL: "https://huggingface.co/org/repo/blob/main/model.gguf", HFEndpoint: hangSrv.URL, Client: client,
	})
	if !errors.As(err, &prep) || prep.Reason != modelResolveFailed || prep.Details["failure_cause"] != "network_timeout" {
		t.Fatalf("expected network_timeout PreparationError, got %T: %v", err, err)
	}

	// 3. DownloadFile cancelled during open -> raw context.Canceled.
	dlCancelCtx, dlCancel := context.WithCancel(context.Background())
	go func() {
		<-started
		dlCancel()
	}()
	_, err = DownloadFile(dlCancelCtx, DownloadFileOptions{
		URL: hangSrv.URL + "/file.bin", DestPath: filepath.Join(t.TempDir(), "file.part"),
		Client: client, Concurrency: 1, Timeout: 10 * time.Second,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on DownloadFile cancel, got %T: %v", err, err)
	}
	if errors.As(err, &prep) {
		t.Fatalf("DownloadFile cancel must not wrap into PreparationError, got %+v", prep)
	}

	// 4. DownloadFile timeout -> PreparationError(network_timeout).
	dlTimeoutCtx, dlCancelTimeout := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer dlCancelTimeout()
	zeroRetries := 0
	_, err = DownloadFile(dlTimeoutCtx, DownloadFileOptions{
		URL: hangSrv.URL + "/file.bin", DestPath: filepath.Join(t.TempDir(), "timeout.part"),
		Client: client, Concurrency: 1, MaxChunkRetries: &zeroRetries, Timeout: 10 * time.Second,
	})
	if !errors.As(err, &prep) || prep.Details["failure_cause"] != "network_timeout" {
		t.Fatalf("expected network_timeout on DownloadFile timeout, got %T: %v", err, err)
	}

	// 5. Parallel range download cancelled during chunk 2 -> raw context.Canceled.
	chunk2Started := make(chan struct{}, 2)
	rangeSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=0-") {
			body := bytes.Repeat([]byte("A"), 64*1024)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(body)-1, 128*1024))
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body)
			return
		}
		select {
		case chunk2Started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer rangeSrv.Close()
	rangeClient, err := NewHTTPClientWithTransport("", 10*time.Second, rangeSrv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	parCtx, parCancel := context.WithCancel(context.Background())
	go func() {
		<-chunk2Started
		parCancel()
	}()
	_, err = DownloadFile(parCtx, DownloadFileOptions{
		URL: rangeSrv.URL + "/parallel.bin", DestPath: filepath.Join(t.TempDir(), "parallel.part"),
		Client: rangeClient, ChunkBytes: 64 * 1024, Concurrency: 2, Timeout: 10 * time.Second,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on parallel DownloadFile cancel, got %T: %v", err, err)
	}
	if errors.As(err, &prep) {
		t.Fatalf("parallel DownloadFile cancel must not wrap into PreparationError, got %+v", prep)
	}
}

func TestHTTP200BodyIdleTimeoutReturnsNetworkTimeoutNotCanceled(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	writeFirstByte := true
	bodyStallStarted := make(chan struct{}, 4)

	stallSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "20")
		w.WriteHeader(http.StatusOK)
		if writeFirstByte {
			_, _ = w.Write([]byte("X"))
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case bodyStallStarted <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer stallSrv.Close()

	shortClient, err := NewHTTPClientWithTransport("", 150*time.Millisecond, stallSrv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	zeroRetries := 0

	// 1. Fresh HTTP 200 stream stalling mid-body -> download_body / network_timeout (NOT context.Canceled).
	_, err = DownloadFile(context.Background(), DownloadFileOptions{
		URL: stallSrv.URL + "/fresh.bin", DestPath: filepath.Join(t.TempDir(), "fresh.part"),
		Client: shortClient, Concurrency: 1, MaxChunkRetries: &zeroRetries, Timeout: 150 * time.Millisecond,
	})
	var prep *PreparationError
	if errors.Is(err, context.Canceled) || !errors.As(err, &prep) ||
		prep.Details["failure_stage"] != "download_body" || prep.Details["failure_cause"] != "network_timeout" {
		t.Fatalf("fresh HTTP 200 body idle timeout: got %T (%v), want download_body/network_timeout", err, err)
	}

	// 2. Resume receiving 200 OK and stalling on first-chunk peek -> download_body / network_timeout.
	writeFirstByte = false
	resumePart := filepath.Join(t.TempDir(), "resume.part")
	if err := os.WriteFile(resumePart, []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = DownloadFile(context.Background(), DownloadFileOptions{
		URL: stallSrv.URL + "/resume.bin", DestPath: resumePart, Resume: true,
		Client: shortClient, Concurrency: 1, MaxChunkRetries: &zeroRetries, Timeout: 150 * time.Millisecond,
	})
	if errors.Is(err, context.Canceled) || !errors.As(err, &prep) ||
		prep.Details["failure_stage"] != "download_body" || prep.Details["failure_cause"] != "network_timeout" {
		t.Fatalf("resume HTTP 200 first-chunk idle timeout: got %T (%v), want download_body/network_timeout", err, err)
	}

	// 3. Real caller cancellation during stalled HTTP 200 body -> context.Canceled.
	writeFirstByte = true
	for len(bodyStallStarted) > 0 {
		<-bodyStallStarted
	}
	longClient, err := NewHTTPClientWithTransport("", 10*time.Second, stallSrv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		<-bodyStallStarted
		cancel()
	}()
	_, err = DownloadFile(cancelCtx, DownloadFileOptions{
		URL: stallSrv.URL + "/cancel.bin", DestPath: filepath.Join(t.TempDir(), "cancel.part"),
		Client: longClient, Concurrency: 1, MaxChunkRetries: &zeroRetries, Timeout: 10 * time.Second,
	})
	if !errors.Is(err, context.Canceled) || errors.As(err, &prep) {
		t.Fatalf("caller cancel during HTTP 200 body: got %T (%v), want raw context.Canceled", err, err)
	}
}
