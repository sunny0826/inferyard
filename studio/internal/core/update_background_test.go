package core

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestBackgroundUpdatePeriodicCheckAndAutoDownload(t *testing.T) {
	m := newMockUpdateServer(t, bytes.Repeat([]byte("inferyard-auto-update-"), 2048))
	m.tag.Store("v0.9.9")

	s := newLinuxUpdateSvc(t, m.srv.URL+"/latest", func(o *UpdateOptions) {
		o.CheckInterval, o.AutoDownloadRetryDelay = 20*time.Millisecond, 10*time.Millisecond
	})
	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return s.UpdateStatus().State == UpdateUpToDate })

	m.tag.Store("v0.10.0")
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.0"
	})
}

func TestBackgroundUpdateCheckFailureRetriesAndAutoDownloadRetries(t *testing.T) {
	m := newMockUpdateServer(t, bytes.Repeat([]byte("inferyard-retry-payload-"), 1024))
	m.failFirstCheck, m.failFirstAsset = true, true

	s := newLinuxUpdateSvc(t, m.srv.URL+"/latest", func(o *UpdateOptions) {
		o.CheckInterval, o.CheckRetryDelay = 5*time.Second, 15*time.Millisecond
		o.AutoDownloadRetryDelay, o.AutoDownloadMaxRetries = 15*time.Millisecond, 2
	})
	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return s.UpdateStatus().State == UpdateReadyToApply })

	if got := m.checkHits.Load(); got != 2 {
		t.Fatalf("expected 2 check hits (503 + retry), got %d", got)
	}
	if got := m.assetHits.Load(); got != 2 {
		t.Fatalf("expected 2 asset hits (502 + retry), got %d", got)
	}
}

func TestBackgroundAutoDownloadSkipsRetryOnNonTransientErrors(t *testing.T) {
	m := newMockUpdateServer(t, bytes.Repeat([]byte("inferyard-bad-checksum-"), 512))
	m.checksumHex = sha256Hex([]byte("different-payload"))

	for _, tc := range []struct {
		code string
		want bool
	}{
		{"update_staging_failed", false},
		{"update_checksum_mismatch", false},
		{"update_download_failed", true},
	} {
		if got := isRetryableAutoDownloadError(&updateCheckError{code: tc.code}); got != tc.want {
			t.Fatalf("isRetryableAutoDownloadError(%q) = %v, want %v", tc.code, got, tc.want)
		}
	}

	s := newLinuxUpdateSvc(t, m.srv.URL+"/latest", func(o *UpdateOptions) {
		o.CheckInterval, o.AutoDownloadRetryDelay, o.AutoDownloadMaxRetries = -1, 5*time.Millisecond, 2
	})
	s.StartBackgroundUpdateCheck()
	wait(t, func() bool { return m.assetHits.Load() == 1 && s.UpdateStatus().State == UpdateAvailable })
	time.Sleep(35 * time.Millisecond)
	if got := m.assetHits.Load(); got != 1 {
		t.Fatalf("expected checksum mismatch not to retry auto-download, got %d asset hits", got)
	}
}

func TestBackgroundLoopContinuesAfterPendingApplyErrorRecovery(t *testing.T) {
	m := newMockUpdateServer(t, bytes.Repeat([]byte("inferyard-win-recovery-"), 1024))
	m.tag.Store("v0.9.9")

	stagingRoot := filepath.Join(t.TempDir(), "staging")
	mustWriteFile(t, filepath.Join(stagingRoot, updateErrorRecordFile),
		[]byte(`{"version":"0.9.9","release_url":"`+m.srv.URL+`/releases/v0.9.9","exit_code":1}`), 0o600)

	s := newLinuxUpdateSvc(t, m.srv.URL+"/latest", func(o *UpdateOptions) {
		o.StagingRoot, o.CheckInterval, o.AutoDownloadRetryDelay = stagingRoot, 20*time.Millisecond, 10*time.Millisecond
	})
	s.StartBackgroundUpdateCheck()
	if got := s.UpdateStatus(); got.State != UpdateError || got.ErrorCode != "update_windows_install_failed" {
		t.Fatalf("expected pending apply error surfaced, got %+v", got)
	}
	time.Sleep(35 * time.Millisecond)
	if got := s.UpdateStatus(); got.State != UpdateError || got.ErrorCode != "update_windows_install_failed" {
		t.Fatalf("expected background loop to preserve UpdateError, got %+v", got)
	}
	if st, err := s.CheckForUpdate(context.Background()); err != nil || st.State != UpdateUpToDate {
		t.Fatalf("expected manual recovery check to reach up_to_date, got state=%+v err=%v", st, err)
	}
	m.tag.Store("v0.10.0")
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.0"
	})
}

func TestBackgroundAutoDownloadRespectsUserCancelAndPreservesAvailableOnError(t *testing.T) {
	m := newMockUpdateServer(t, bytes.Repeat([]byte("inferyard-cancel-payload-"), 2048))
	m.slowDownload.Store(true)

	s := newLinuxUpdateSvc(t, m.srv.URL+"/latest", func(o *UpdateOptions) {
		o.CheckInterval, o.CheckRetryDelay, o.AutoDownloadRetryDelay = 20*time.Millisecond, 20*time.Millisecond, 10*time.Millisecond
	})
	s.StartBackgroundUpdateCheck()
	waitChan(t, m.firstAssetStarted, "timed out waiting for first auto-download request")

	if cancelled := s.CancelUpdate(); cancelled.State != UpdateAvailable {
		t.Fatalf("expected CancelUpdate to return available, got %+v", cancelled)
	}

	hitsAfterCancel := m.checkHits.Load()
	wait(t, func() bool { return m.checkHits.Load() >= hitsAfterCancel+2 })
	if got := m.assetHits.Load(); got != 1 {
		t.Fatalf("expected cancelled version not to re-trigger auto-download, got %d asset hits", got)
	}
	if st := s.UpdateStatus(); st.State != UpdateAvailable {
		t.Fatalf("expected state to stay available after cancel, got %+v", st)
	}

	m.failChecks.Store(true)
	hitsBeforeErr := m.checkHits.Load()
	wait(t, func() bool { return m.checkHits.Load() >= hitsBeforeErr+1 })
	if st := s.UpdateStatus(); st.State != UpdateAvailable || st.Release == nil || st.Release.Version != "0.10.0" {
		t.Fatalf("expected transient background check failure to preserve available state, got %+v", st)
	}

	m.slowDownload.Store(false)
	m.tag.Store("v0.10.1")
	m.failChecks.Store(false)
	wait(t, func() bool {
		st := s.UpdateStatus()
		return st.State == UpdateReadyToApply && st.Release != nil && st.Release.Version == "0.10.1"
	})
}
