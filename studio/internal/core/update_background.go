package core

import (
	"context"
	"errors"
	"log"
	"time"
)

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func (m *updateManager) nextBackgroundCheckDelay(checkErr error) time.Duration {
	if m.opts.CheckInterval < 0 {
		return 0
	}
	if checkErr != nil && !errors.Is(checkErr, context.Canceled) {
		retry := m.opts.CheckRetryDelay
		if retry > 0 && (m.opts.CheckInterval == 0 || retry < m.opts.CheckInterval) {
			return retry
		}
	}
	return m.opts.CheckInterval
}

func (m *updateManager) runBackgroundLoop(ctx context.Context) {
	if !sleepContext(ctx, m.opts.StartupDelay) {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		st, err := m.checkForUpdate(ctx, false)
		if err != nil {
			if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
				log.Printf("update: background check failed: %v", err)
			}
		} else {
			m.maybeAutoDownload(ctx, st, false)
		}
		nextDelay := m.nextBackgroundCheckDelay(err)
		if nextDelay <= 0 || !sleepContext(ctx, nextDelay) {
			return
		}
	}
}

func (m *updateManager) shouldAutoDownload(st UpdateState) bool {
	if m.opts.DisableAutoDownload || st.State != UpdateAvailable || !st.CanSelfUpdate ||
		st.Release == nil || st.Release.AssetURL == "" || st.Release.ChecksumsURL == "" {
		return false
	}
	m.mu.Lock()
	cancelledVer := m.userCancelledVersion
	m.mu.Unlock()
	if cancelledVer != "" && cancelledVer == st.Release.Version {
		return false
	}
	return true
}

func (m *updateManager) maybeAutoDownload(ctx context.Context, st UpdateState, async bool) {
	if !m.shouldAutoDownload(st) {
		return
	}
	targetVersion := st.Release.Version
	run := func() {
		m.runAutoDownloadWithRetry(ctx, st.Seq, targetVersion)
	}
	if async {
		go run()
		return
	}
	run()
}

func (m *updateManager) runAutoDownloadWithRetry(ctx context.Context, expectedSeq uint64, targetVersion string) {
	maxRetries := m.opts.AutoDownloadMaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	seq := expectedSeq
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			return
		}
		st, err := m.downloadUpdateWithSeq(ctx, false, seq)
		if err == nil {
			return
		}
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return
		}
		log.Printf("update: background auto-download attempt %d/%d failed: %v", attempt+1, maxRetries+1, err)
		if attempt >= maxRetries || !isRetryableAutoDownloadError(err) {
			return
		}
		if !m.canContinueAutoDownloadRetry(targetVersion, st.Seq) {
			return
		}
		if !sleepContext(ctx, m.autoDownloadRetryDelay(attempt)) {
			return
		}
		if !m.canContinueAutoDownloadRetry(targetVersion, st.Seq) {
			return
		}
		seq = st.Seq
	}
}

func (m *updateManager) canContinueAutoDownloadRetry(targetVersion string, expectedSeq uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.opts.DisableAutoDownload || m.applyInFlight {
		return false
	}
	if m.state.State != UpdateAvailable || m.state.Seq != expectedSeq || !m.state.CanSelfUpdate || m.state.Release == nil {
		return false
	}
	if targetVersion != "" && m.state.Release.Version != targetVersion {
		return false
	}
	if m.userCancelledVersion != "" && m.userCancelledVersion == m.state.Release.Version {
		return false
	}
	return m.state.Release.AssetURL != "" && m.state.Release.ChecksumsURL != ""
}

func (m *updateManager) autoDownloadRetryDelay(attempt int) time.Duration {
	base := m.opts.AutoDownloadRetryDelay
	if base <= 0 {
		return 0
	}
	delay := base
	for i := 0; i < attempt && i < 6; i++ {
		delay *= 2
	}
	return delay
}

func isRetryableAutoDownloadError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var ce *updateCheckError
	if errors.As(err, &ce) {
		switch ce.code {
		case "update_busy",
			"update_not_available",
			"update_asset_missing",
			"update_checksums_missing",
			"update_invalid_proxy",
			"update_invalid_url",
			"update_checksum_missing":
			return false
		}
	}
	return true
}
