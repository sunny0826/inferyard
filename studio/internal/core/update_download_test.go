package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func parseUpdateRangeHeader(h string, total int64) (start, end int64, ok bool) {
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	parts := strings.SplitN(strings.TrimPrefix(h, "bytes="), "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	s, err1 := strconv.ParseInt(parts[0], 10, 64)
	if err1 != nil || s < 0 {
		return 0, 0, false
	}
	if parts[1] == "" {
		return s, total - 1, true
	}
	e, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err2 != nil || e < s {
		return 0, 0, false
	}
	if e >= total {
		e = total - 1
	}
	return s, e, true
}

func TestUpdateDownloadRange206ResumeAnd416Complete(t *testing.T) {
	payload := bytes.Repeat([]byte("inferyard-range-update-payload-"), 4096)
	wantSHA := sha256Hex(payload)
	assetName := "inferyard-studio-v0.10.0-linux-amd64.tar.gz"
	resumePrefix := int64(32 * 1024)

	var mu sync.Mutex
	var requestedStarts []int64
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: "v0.10.0", HTMLURL: srv.URL + "/releases/v0.10.0",
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(wantSHA + "  " + assetName + "\n"))
		case "/asset":
			total := int64(len(payload))
			start, end, ok := parseUpdateRangeHeader(r.Header.Get("Range"), total)
			if !ok {
				w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
				_, _ = w.Write(payload)
				return
			}
			mu.Lock()
			requestedStarts = append(requestedStarts, start)
			mu.Unlock()
			if start >= total {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			slice := payload[start : end+1]
			w.Header().Set("ETag", `"`+wantSHA+`"`)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			w.Header().Set("Content-Length", strconv.FormatInt(int64(len(slice)), 10))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}
	}))
	defer srv.Close()

	// Part 1: Pre-existing .part file resumes via HTTP 206 without re-fetching prefix bytes.
	stagingRoot := filepath.Join(t.TempDir(), "staging")
	partDir := updateStagingDirPath(stagingRoot, "0.10.0")
	must(t, os.MkdirAll(partDir, 0o700))
	mustWriteFile(t, filepath.Join(partDir, assetName+".part"), payload[:resumePrefix], 0o600)

	s := newLinuxUpdateSvc(t, srv.URL+"/latest", func(o *UpdateOptions) {
		o.StagingRoot, o.DisableAutoDownload = stagingRoot, true
	})
	_, err := s.CheckForUpdate(context.Background())
	must(t, err)

	st, err := s.updater.downloadUpdate(context.Background(), true)
	if err != nil || st.State != UpdateReadyToApply || st.DownloadedBytes != int64(len(payload)) {
		t.Fatalf("resumed update download failed: state=%+v err=%v", st, err)
	}
	mu.Lock()
	starts := append([]int64(nil), requestedStarts...)
	requestedStarts = nil
	mu.Unlock()
	if len(starts) == 0 {
		t.Fatal("expected HTTP Range requests during update resume")
	}
	for _, start := range starts {
		if start < resumePrefix {
			t.Fatalf("update resume re-fetched offset %d < %d", start, resumePrefix)
		}
	}
	s.updater.mu.Lock()
	artifactPath := s.updater.stagedArtifact
	s.updater.mu.Unlock()
	if raw, readErr := os.ReadFile(artifactPath); readErr != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("resumed update artifact mismatch: err=%v len=%d", readErr, len(raw))
	}

	// Part 2: Complete .part file receives HTTP 416 and promotes atomically after SHA-256 verification.
	stagingRoot2 := filepath.Join(t.TempDir(), "staging-416")
	partDir2 := updateStagingDirPath(stagingRoot2, "0.10.0")
	must(t, os.MkdirAll(partDir2, 0o700))
	mustWriteFile(t, filepath.Join(partDir2, assetName+".part"), payload, 0o600)

	s2 := newLinuxUpdateSvc(t, srv.URL+"/latest", func(o *UpdateOptions) {
		o.StagingRoot, o.DisableAutoDownload = stagingRoot2, true
	})
	_, err = s2.CheckForUpdate(context.Background())
	must(t, err)
	st2, err := s2.updater.downloadUpdate(context.Background(), true)
	if err != nil || st2.State != UpdateReadyToApply || st2.DownloadedBytes != int64(len(payload)) {
		t.Fatalf("416 complete update resume failed: state=%+v err=%v", st2, err)
	}
}

func TestUpdateDownloadRejectsUntrustedRedirect(t *testing.T) {
	payload := []byte("update-payload")
	wantSHA := sha256Hex(payload)
	assetName := "inferyard-studio-v0.10.0-linux-amd64.tar.gz"
	var redirectHit atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: "v0.10.0", HTMLURL: srv.URL + "/releases/v0.10.0",
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(wantSHA + "  " + assetName + "\n"))
		case "/asset":
			redirectHit.Store(true)
			// validateUpdateURL rejects URLs containing userinfo credentials even when AllowInsecureHTTP is true.
			http.Redirect(w, r, "http://evil:secret@127.0.0.1:1/asset", http.StatusFound)
		}
	}))
	defer srv.Close()

	stagingRoot := filepath.Join(t.TempDir(), "staging-redir")
	s := newLinuxUpdateSvc(t, srv.URL+"/latest", func(o *UpdateOptions) {
		o.StagingRoot, o.DisableAutoDownload = stagingRoot, true
	})
	_, err := s.CheckForUpdate(context.Background())
	must(t, err)

	st, err := s.updater.downloadUpdate(context.Background(), true)
	if err == nil || !redirectHit.Load() || st.State != UpdateError || st.ErrorCode != "update_invalid_url" {
		t.Fatalf("expected untrusted redirect rejected with update_invalid_url, got state=%+v err=%v hit=%v", st, err, redirectHit.Load())
	}
	if entries, _ := os.ReadDir(stagingRoot); len(entries) != 0 {
		t.Fatalf("expected staging dir removed after untrusted redirect, got %v", entries)
	}
}
