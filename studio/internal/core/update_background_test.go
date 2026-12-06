package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackgroundUpdatePeriodicCheckAndAutoDownload(t *testing.T) {
	payload := bytes.Repeat([]byte("inferyard-auto-update-"), 2048)
	var latestTag atomic.Value
	latestTag.Store("v0.9.9")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tag, _ := latestTag.Load().(string)
		ver := tag[1:]
		assetName := "inferyard-studio-v" + ver + "-linux-amd64.tar.gz"
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: tag,
				HTMLURL: srv.URL + "/releases/" + tag,
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/asset":
			_, _ = w.Write(payload)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(sha256Hex(payload) + "  " + assetName + "\n"))
		}
	}))
	defer srv.Close()

	s := newUpdateTestService(t, UpdateOptions{
		APIURL:                 srv.URL + "/latest",
		CurrentVersion:         "0.9.9",
		GOOS:                   "linux",
		GOARCH:                 "amd64",
		StartupDelay:           5 * time.Millisecond,
		CheckInterval:          20 * time.Millisecond,
		AutoDownloadRetryDelay: 10 * time.Millisecond,
		InspectTarget: func() updateInstallTarget {
			return updateInstallTarget{CanSelfUpdate: true, ExePath: "/opt/inferyard/inferyard-studio"}
		},
	})

	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return s.UpdateStatus().State == UpdateUpToDate })

	latestTag.Store("v0.10.0")
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.0"
	})
}

func TestBackgroundUpdateCheckFailureRetriesAndAutoDownloadRetries(t *testing.T) {
	payload := bytes.Repeat([]byte("inferyard-retry-payload-"), 1024)
	var checkHits atomic.Int32
	var assetHits atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			if checkHits.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: "v0.10.0",
				HTMLURL: srv.URL + "/releases/v0.10.0",
				Assets: []githubReleaseAsset{
					{Name: "inferyard-studio-v0.10.0-linux-amd64.tar.gz", BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/asset":
			if assetHits.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write(payload)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(sha256Hex(payload) + "  inferyard-studio-v0.10.0-linux-amd64.tar.gz\n"))
		}
	}))
	defer srv.Close()

	s := newUpdateTestService(t, UpdateOptions{
		APIURL:                 srv.URL + "/latest",
		CurrentVersion:         "0.9.9",
		GOOS:                   "linux",
		GOARCH:                 "amd64",
		StartupDelay:           5 * time.Millisecond,
		CheckInterval:          5 * time.Second,
		CheckRetryDelay:        15 * time.Millisecond,
		AutoDownloadRetryDelay: 15 * time.Millisecond,
		AutoDownloadMaxRetries: 2,
		InspectTarget: func() updateInstallTarget {
			return updateInstallTarget{CanSelfUpdate: true, ExePath: "/opt/inferyard/inferyard-studio"}
		},
	})

	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return s.UpdateStatus().State == UpdateReadyToApply })

	if got := checkHits.Load(); got != 2 {
		t.Fatalf("expected exactly 2 check hits (initial 503 + retry before next periodic interval), got %d", got)
	}
	if got := assetHits.Load(); got != 2 {
		t.Fatalf("expected exactly 2 asset hits (initial 502 + fast backoff retry), got %d", got)
	}
}

func TestBackgroundAutoDownloadSkipsRetryOnNonTransientErrors(t *testing.T) {
	payload := bytes.Repeat([]byte("inferyard-bad-checksum-"), 512)
	var assetHits atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: "v0.10.0",
				HTMLURL: srv.URL + "/releases/v0.10.0",
				Assets: []githubReleaseAsset{
					{Name: "inferyard-studio-v0.10.0-linux-amd64.tar.gz", BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/asset":
			assetHits.Add(1)
			_, _ = w.Write(payload)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(sha256Hex([]byte("different-payload")) + "  inferyard-studio-v0.10.0-linux-amd64.tar.gz\n"))
		}
	}))
	defer srv.Close()

	if isRetryableAutoDownloadError(&updateCheckError{code: "update_staging_failed"}) {
		t.Fatal("expected update_staging_failed not to be retryable")
	}
	if isRetryableAutoDownloadError(&updateCheckError{code: "update_checksum_mismatch"}) {
		t.Fatal("expected update_checksum_mismatch not to be retryable")
	}
	if !isRetryableAutoDownloadError(&updateCheckError{code: "update_download_failed"}) {
		t.Fatal("expected update_download_failed to be retryable")
	}

	s := newUpdateTestService(t, UpdateOptions{
		APIURL:                 srv.URL + "/latest",
		CurrentVersion:         "0.9.9",
		GOOS:                   "linux",
		GOARCH:                 "amd64",
		StartupDelay:           5 * time.Millisecond,
		CheckInterval:          -1,
		AutoDownloadRetryDelay: 5 * time.Millisecond,
		AutoDownloadMaxRetries: 2,
		InspectTarget: func() updateInstallTarget {
			return updateInstallTarget{CanSelfUpdate: true, ExePath: "/opt/inferyard/inferyard-studio"}
		},
	})

	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return assetHits.Load() == 1 && s.UpdateStatus().State == UpdateAvailable })
	time.Sleep(35 * time.Millisecond)
	if got := assetHits.Load(); got != 1 {
		t.Fatalf("expected checksum mismatch not to retry auto-download, got %d asset hits", got)
	}
}

func TestBackgroundLoopContinuesAfterPendingApplyErrorRecovery(t *testing.T) {
	payload := bytes.Repeat([]byte("inferyard-win-recovery-"), 1024)
	var latestTag atomic.Value
	latestTag.Store("v0.9.9")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tag, _ := latestTag.Load().(string)
		ver := tag[1:]
		assetName := "inferyard-studio-v" + ver + "-linux-amd64.tar.gz"
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: tag,
				HTMLURL: srv.URL + "/releases/" + tag,
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/asset":
			_, _ = w.Write(payload)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(sha256Hex(payload) + "  " + assetName + "\n"))
		}
	}))
	defer srv.Close()

	stagingRoot := filepath.Join(t.TempDir(), "staging")
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	errFile := filepath.Join(stagingRoot, updateErrorRecordFile)
	if err := os.WriteFile(errFile, []byte(`{"version":"0.9.9","release_url":"`+srv.URL+`/releases/v0.9.9","exit_code":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newUpdateTestService(t, UpdateOptions{
		APIURL:                 srv.URL + "/latest",
		CurrentVersion:         "0.9.9",
		GOOS:                   "linux",
		GOARCH:                 "amd64",
		StagingRoot:            stagingRoot,
		StartupDelay:           5 * time.Millisecond,
		CheckInterval:          20 * time.Millisecond,
		AutoDownloadRetryDelay: 10 * time.Millisecond,
		InspectTarget: func() updateInstallTarget {
			return updateInstallTarget{CanSelfUpdate: true, ExePath: "/opt/inferyard/inferyard-studio"}
		},
	})

	s.StartBackgroundUpdateCheck()
	if got := s.UpdateStatus(); got.State != UpdateError || got.ErrorCode != "update_windows_install_failed" {
		t.Fatalf("expected pending apply error surfaced, got %+v", got)
	}

	// Background loop must preserve UpdateError while unresolved.
	time.Sleep(35 * time.Millisecond)
	if got := s.UpdateStatus(); got.State != UpdateError || got.ErrorCode != "update_windows_install_failed" {
		t.Fatalf("expected background loop to preserve UpdateError, got %+v", got)
	}

	// Once user recovers via manual check, periodic checks in the same session must still discover later releases.
	if st, err := s.CheckForUpdate(context.Background()); err != nil || st.State != UpdateUpToDate {
		t.Fatalf("expected manual recovery check to reach up_to_date, got state=%+v err=%v", st, err)
	}
	latestTag.Store("v0.10.0")
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.0"
	})
}

func TestBackgroundAutoDownloadRespectsUserCancelAndPreservesAvailableOnError(t *testing.T) {
	payload := bytes.Repeat([]byte("inferyard-cancel-payload-"), 2048)
	var latestTag atomic.Value
	latestTag.Store("v0.10.0")
	var slowDownload atomic.Bool
	slowDownload.Store(true)
	var failChecks atomic.Bool
	var checkHits atomic.Int32
	var assetHits atomic.Int32
	firstAssetStarted := make(chan struct{})
	var firstAssetOnce sync.Once

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tag, _ := latestTag.Load().(string)
		ver := tag[1:]
		assetName := "inferyard-studio-v" + ver + "-linux-amd64.tar.gz"
		switch r.URL.Path {
		case "/latest":
			checkHits.Add(1)
			if failChecks.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(githubReleasePayload{
				TagName: tag,
				HTMLURL: srv.URL + "/releases/" + tag,
				Assets: []githubReleaseAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(payload))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 128},
				},
			})
		case "/asset":
			assetHits.Add(1)
			firstAssetOnce.Do(func() { close(firstAssetStarted) })
			if slowDownload.Load() {
				_, _ = w.Write(payload[:1024])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				<-r.Context().Done()
				return
			}
			_, _ = w.Write(payload)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(sha256Hex(payload) + "  " + assetName + "\n"))
		}
	}))
	defer srv.Close()

	s := newUpdateTestService(t, UpdateOptions{
		APIURL:                 srv.URL + "/latest",
		CurrentVersion:         "0.9.9",
		GOOS:                   "linux",
		GOARCH:                 "amd64",
		StartupDelay:           5 * time.Millisecond,
		CheckInterval:          20 * time.Millisecond,
		CheckRetryDelay:        20 * time.Millisecond,
		AutoDownloadRetryDelay: 10 * time.Millisecond,
		InspectTarget: func() updateInstallTarget {
			return updateInstallTarget{CanSelfUpdate: true, ExePath: "/opt/inferyard/inferyard-studio"}
		},
	})

	s.StartBackgroundUpdateCheck()
	select {
	case <-firstAssetStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first auto-download request")
	}

	cancelled := s.CancelUpdate()
	if cancelled.State != UpdateAvailable {
		t.Fatalf("expected CancelUpdate to return available, got %+v", cancelled)
	}

	hitsAfterCancel := checkHits.Load()
	wait(t, func() bool { return checkHits.Load() >= hitsAfterCancel+2 })
	if got := assetHits.Load(); got != 1 {
		t.Fatalf("expected cancelled version not to re-trigger auto-download, got %d asset hits", got)
	}
	if st := s.UpdateStatus(); st.State != UpdateAvailable {
		t.Fatalf("expected state to stay available after cancel, got %+v", st)
	}

	failChecks.Store(true)
	hitsBeforeErr := checkHits.Load()
	wait(t, func() bool { return checkHits.Load() >= hitsBeforeErr+1 })
	if st := s.UpdateStatus(); st.State != UpdateAvailable || st.Release == nil || st.Release.Version != "0.10.0" {
		t.Fatalf("expected transient background check failure to preserve available state, got %+v", st)
	}

	slowDownload.Store(false)
	latestTag.Store("v0.10.1")
	failChecks.Store(false)
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.1"
	})
}
