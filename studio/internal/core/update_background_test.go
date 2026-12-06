package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

	// Publish a newer release while the app remains running.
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
		CheckInterval:          200 * time.Millisecond,
		CheckRetryDelay:        15 * time.Millisecond,
		AutoDownloadRetryDelay: 15 * time.Millisecond,
		AutoDownloadMaxRetries: 2,
		InspectTarget: func() updateInstallTarget {
			return updateInstallTarget{CanSelfUpdate: true, ExePath: "/opt/inferyard/inferyard-studio"}
		},
	})

	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return s.UpdateStatus().State == UpdateReadyToApply })

	if got := checkHits.Load(); got < 2 {
		t.Fatalf("expected background check retry after initial 503, got %d hits", got)
	}
	if got := assetHits.Load(); got < 2 {
		t.Fatalf("expected auto-download retry after initial 502, got %d hits", got)
	}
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
	wait(t, func() bool { return s.UpdateStatus().State == UpdateDownloading })

	cancelled := s.CancelUpdate()
	if cancelled.State != UpdateAvailable {
		t.Fatalf("expected CancelUpdate to return available, got %+v", cancelled)
	}

	// Subsequent periodic checks for the same version must not restart auto-download.
	hitsAfterCancel := checkHits.Load()
	wait(t, func() bool { return checkHits.Load() >= hitsAfterCancel+2 })
	if got := assetHits.Load(); got != 1 {
		t.Fatalf("expected cancelled version not to re-trigger auto-download, got %d asset hits", got)
	}
	if st := s.UpdateStatus(); st.State != UpdateAvailable {
		t.Fatalf("expected state to stay available after cancel, got %+v", st)
	}

	// Transient check errors while available must preserve UpdateAvailable.
	failChecks.Store(true)
	hitsBeforeErr := checkHits.Load()
	wait(t, func() bool { return checkHits.Load() >= hitsBeforeErr+1 })
	if st := s.UpdateStatus(); st.State != UpdateAvailable || st.Release == nil || st.Release.Version != "0.10.0" {
		t.Fatalf("expected transient background check failure to preserve available state, got %+v", st)
	}

	// A newer release must clear the old cancellation guard and auto-download to ready_to_apply.
	slowDownload.Store(false)
	latestTag.Store("v0.10.1")
	failChecks.Store(false)
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.1"
	})
}
