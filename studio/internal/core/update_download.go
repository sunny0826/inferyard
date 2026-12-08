package core

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/transfer"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	updateProgressInterval = 250 * time.Millisecond
	updateDownloadTimeout  = 15 * time.Minute
	updateVerifyTimeout    = 30 * time.Second
)

type updateDownloadSession struct {
	seq                                     uint64
	opCtx                                   context.Context
	cancel                                  context.CancelFunc
	rel                                     UpdateRelease
	currentVer, stagingDir, partPath, final string
}

func parseSHA256Sums(content, targetName string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimSuffix(scanner.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		if strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./") == targetName {
			return sum, true
		}
	}
	return "", false
}

func (m *updateManager) downloadUpdate(ctx context.Context, manual bool) (UpdateState, error) {
	return m.downloadUpdateWithSeq(ctx, manual, 0)
}

func (m *updateManager) downloadUpdateWithSeq(ctx context.Context, manual bool, expectedSeq uint64) (UpdateState, error) {
	ctx = m.defaultCtx(ctx)
	sess, earlySnap, earlyErr, ok := m.beginDownload(ctx, manual, expectedSeq)
	if !ok {
		return earlySnap, earlyErr
	}
	defer sess.cancel()

	if err := m.prepareUpdateStagingDir(&sess); err != nil {
		if errors.Is(err, context.Canceled) {
			return m.currentStateSnapshot(), context.Canceled
		}
		return m.failDownload(sess, manual, err)
	}

	proxy := m.proxy()
	expectedHex, err := m.fetchExpectedChecksum(sess.opCtx, sess.rel, sess.currentVer, proxy)
	if err != nil {
		return m.failDownload(sess, manual, err)
	}

	res, dlErr := m.transferUpdateArtifact(sess, proxy, expectedHex)
	if dlErr != nil {
		return m.failDownload(sess, manual, dlErr)
	}
	return m.finishDownload(sess, res.TotalBytes, expectedHex)
}

func (m *updateManager) currentStateSnapshot() UpdateState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cloneStateLocked()
}

func (m *updateManager) beginDownload(ctx context.Context, manual bool, expectedSeq uint64) (updateDownloadSession, UpdateState, error, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if snap, err, stop := m.checkDownloadPreconditionsLocked(expectedSeq); stop {
		return updateDownloadSession{}, snap, err, false
	}
	rel := *m.state.Release
	if snap, err, bad := m.validateReleaseURLsLocked(rel); bad {
		return updateDownloadSession{}, snap, err, false
	}
	if manual {
		m.userCancelledVersion = ""
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	targetDir := updateStagingDirPath(m.stagingRootDir(), rel.Version)
	if m.stagedDir != "" && m.stagedDir != targetDir {
		m.removeStagedLocked()
	} else {
		m.stagedArtifact, m.stagedSHA256, m.preserveStagingOnExit, m.state.FallbackPath = "", "", false, ""
	}
	m.opSeq++
	m.checkSeq = 0
	opCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	currentVer := m.currentVersionLocked()
	m.state.State, m.state.DownloadedBytes, m.state.TotalBytes = UpdateDownloading, 0, optPositiveInt64(rel.AssetSize)
	m.state.BytesPerSecond, m.state.ErrorCode, m.state.ErrorMessage = nil, "", ""
	m.publishLocked()
	return updateDownloadSession{
		seq: m.opSeq, opCtx: opCtx, cancel: cancel, rel: rel, currentVer: currentVer,
	}, UpdateState{}, nil, true
}

func (m *updateManager) checkDownloadPreconditionsLocked(expectedSeq uint64) (UpdateState, error, bool) {
	if m.applyInFlight {
		return m.cloneStateLocked(), newUpdateErr("update_busy", "core.update.err.busy"), true
	}
	if expectedSeq != 0 && (m.state.Seq != expectedSeq || m.state.State != UpdateAvailable) {
		return m.cloneStateLocked(), nil, true
	}
	if m.state.State == UpdateReadyToApply && m.stagedArtifact != "" {
		if st, err := os.Stat(m.stagedArtifact); err == nil && st.Mode().IsRegular() {
			return m.cloneStateLocked(), nil, true
		}
	}
	switch m.state.State {
	case UpdateChecking, UpdateDownloading, UpdateVerifying, UpdateApplying:
		return m.cloneStateLocked(), newUpdateErr("update_busy", "core.update.err.busy"), true
	}
	if m.state.Release == nil {
		return m.cloneStateLocked(), newUpdateErr("update_not_available", "core.update.err.not_available"), true
	}
	return UpdateState{}, nil, false
}

func (m *updateManager) validateReleaseURLsLocked(rel UpdateRelease) (UpdateState, error, bool) {
	if rel.AssetName == "" || !validateUpdateURL(rel.AssetURL, m.opts.AllowInsecureHTTP) {
		snap, err := m.setErrorLocked("update_asset_missing", l10n.TR("core.update.err.asset_missing"))
		return snap, err, true
	}
	if !validateUpdateURL(rel.ChecksumsURL, m.opts.AllowInsecureHTTP) {
		snap, err := m.setErrorLocked("update_checksums_missing", l10n.TR("core.update.err.checksums_missing"))
		return snap, err, true
	}
	return UpdateState{}, nil, false
}

func updateStagingDirPath(baseDir, ver string) string {
	cleanVer := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, strings.TrimSpace(ver))
	if cleanVer == "" {
		cleanVer = "unknown"
	}
	return filepath.Join(baseDir, "update-v"+cleanVer)
}

func (m *updateManager) prepareUpdateStagingDir(sess *updateDownloadSession) error {
	baseDir, err := m.stagingBaseDir()
	if err != nil {
		return newUpdateErr("update_staging_failed", "core.update.err.staging_dir_failed", err)
	}
	stagingDir := updateStagingDirPath(baseDir, sess.rel.Version)
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return newUpdateErr("update_staging_failed", "core.update.err.staging_dir_failed", err)
	}
	sess.stagingDir = stagingDir
	sess.partPath = filepath.Join(stagingDir, sess.rel.AssetName+".part")
	sess.final = filepath.Join(stagingDir, sess.rel.AssetName)
	_ = os.Remove(sess.final)

	m.mu.Lock()
	defer m.mu.Unlock()
	if sess.seq != m.opSeq {
		_ = os.RemoveAll(stagingDir)
		return context.Canceled
	}
	m.stagedDir = stagingDir
	return nil
}

func (m *updateManager) validateDownloadURL(raw string) error {
	if !validateUpdateURL(raw, m.opts.AllowInsecureHTTP) {
		return fmt.Errorf("untrusted update url: %s", raw)
	}
	return nil
}

func (m *updateManager) fetchExpectedChecksum(ctx context.Context, rel UpdateRelease, currentVer, proxy string) (string, error) {
	client, err := m.httpClient(proxy, updateVerifyTimeout)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.ChecksumsURL, nil)
	if err != nil {
		return "", newUpdateErr("update_verify_failed", "core.update.err.verify_request_failed", err)
	}
	req.Header.Set("User-Agent", "InferYard-Studio/"+strings.TrimPrefix(currentVer, "v"))
	resp, err := m.wrapUpdateRedirectClient(client).Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return "", context.Canceled
		}
		if errors.Is(err, transfer.ErrInvalidURL) {
			return "", newUpdateErr("update_invalid_url", "core.update.err.invalid_url", err)
		}
		return "", newUpdateErr("update_verify_failed", "core.update.err.verify_download_failed", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", &updateCheckError{code: "update_verify_failed", message: l10n.TRf("core.update.err.verify_http_status", "status", strconv.Itoa(resp.StatusCode))}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return "", context.Canceled
		}
		return "", newUpdateErr("update_verify_failed", "core.update.err.verify_read_failed", err)
	}
	expectedHex, ok := parseSHA256Sums(string(raw), rel.AssetName)
	if !ok {
		return "", newUpdateErr("update_checksum_missing", "core.update.err.checksum_missing")
	}
	return expectedHex, nil
}

func (m *updateManager) wrapUpdateRedirectClient(base *http.Client) *http.Client {
	copied := *base
	prev := copied.CheckRedirect
	copied.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if prev != nil {
			if err := prev(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if err := m.validateDownloadURL(req.URL.String()); err != nil {
			return fmt.Errorf("%w: %w", transfer.ErrInvalidURL, err)
		}
		return nil
	}
	return &copied
}

func (m *updateManager) transferUpdateArtifact(sess updateDownloadSession, proxy, expectedHex string) (transfer.DownloadResult, error) {
	client, err := m.httpClient(proxy, updateDownloadTimeout)
	if err != nil {
		return transfer.DownloadResult{}, err
	}
	headers := make(http.Header)
	headers.Set("User-Agent", "InferYard-Studio/"+strings.TrimPrefix(sess.currentVer, "v"))

	var emitMu sync.Mutex
	var lastEmit time.Time
	onProgress := func(p transfer.Progress) {
		emitMu.Lock()
		nowTime := time.Now()
		isDone := p.Total > 0 && p.Downloaded >= p.Total
		if !isDone && !lastEmit.IsZero() && nowTime.Sub(lastEmit) < updateProgressInterval {
			emitMu.Unlock()
			return
		}
		lastEmit = nowTime
		emitMu.Unlock()
		m.publishDownloadProgress(sess.seq, sess.rel.AssetSize, p)
	}

	res, err := transfer.Download(sess.opCtx, transfer.DownloadRequest{
		URL:            sess.rel.AssetURL,
		DestPath:       sess.final,
		PartPath:       sess.partPath,
		ExpectedSHA256: expectedHex,
		Resume:         true,
		Client:         client,
		Headers:        headers,
		ValidateURL:    m.validateDownloadURL,
		OnProgress:     onProgress,
	})
	if err != nil {
		return transfer.DownloadResult{}, mapTransferError(sess.opCtx, err)
	}
	return res, nil
}

func (m *updateManager) publishDownloadProgress(seq uint64, fallbackSize int64, p transfer.Progress) {
	total := optPositiveInt64(cmp.Or(p.Total, fallbackSize))
	var rate *float64
	if p.BytesPerSecond > 0 {
		rate = ptr(p.BytesPerSecond)
	}
	m.mu.Lock()
	if seq == m.opSeq {
		m.state.DownloadedBytes, m.state.BytesPerSecond = p.Downloaded, rate
		if total != nil {
			m.state.TotalBytes = total
		}
		m.publishLocked()
	}
	m.mu.Unlock()
}

func mapTransferError(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return context.Canceled
	}
	if errors.Is(err, transfer.ErrChecksumMismatch) {
		return newUpdateErr("update_checksum_mismatch", "core.update.err.download_checksum_mismatch", err)
	}
	if errors.Is(err, transfer.ErrInvalidURL) {
		return newUpdateErr("update_invalid_url", "core.update.err.invalid_url", err)
	}
	var httpErr *transfer.HTTPStatusError
	if errors.As(err, &httpErr) {
		return &updateCheckError{
			code:    "update_download_failed",
			message: l10n.TRf("core.update.err.download_http_status", "status", strconv.Itoa(httpErr.StatusCode)),
			cause:   err,
		}
	}
	var fioErr *transfer.FileIOError
	if errors.As(err, &fioErr) {
		return newUpdateErr("update_staging_failed", updateFileIOErrorKey(fioErr.Op), err)
	}
	return newUpdateErr("update_download_failed", "core.update.err.download_interrupted", err)
}

func updateFileIOErrorKey(op string) string {
	switch op {
	case "open", "mkdir", "stat", "truncate":
		return "core.update.err.temp_file_open_failed"
	case "write":
		return "core.update.err.temp_file_write_failed"
	case "sync", "close":
		return "core.update.err.temp_file_sync_failed"
	case "rename":
		return "core.update.err.staging_finalize_failed"
	default:
		return "core.update.err.staging_dir_failed"
	}
}

func (m *updateManager) finishDownload(sess updateDownloadSession, downloaded int64, expectedHex string) (UpdateState, error) {
	var workloads UpdateActiveWorkloads
	if m.service != nil {
		workloads = m.service.ActiveUpdateWorkloads()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess.seq != m.opSeq {
		_ = os.RemoveAll(sess.stagingDir)
		return m.cloneStateLocked(), context.Canceled
	}
	m.cancel, m.stagedArtifact, m.stagedSHA256 = nil, sess.final, expectedHex
	m.state.State, m.state.DownloadedBytes, m.state.TotalBytes = UpdateReadyToApply, downloaded, ptr(downloaded)
	m.state.BytesPerSecond, m.state.ErrorCode, m.state.ErrorMessage, m.state.Workloads = nil, "", "", workloads
	m.publishLocked()
	return m.cloneStateLocked(), nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (m *updateManager) resetToAvailableOrIdleLocked(recordCancel bool) {
	m.state.DownloadedBytes, m.state.BytesPerSecond, m.state.ErrorCode, m.state.ErrorMessage = 0, nil, "", ""
	if m.state.Release != nil {
		if recordCancel {
			m.userCancelledVersion = m.state.Release.Version
		}
		m.state.State, m.state.TotalBytes = UpdateAvailable, optPositiveInt64(m.state.Release.AssetSize)
		return
	}
	m.state.State, m.state.TotalBytes = UpdateIdle, nil
}

func shouldPreserveUpdatePart(sess updateDownloadSession, err error) bool {
	if sess.stagingDir == "" || sess.partPath == "" || sess.opCtx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}
	var ce *updateCheckError
	if !errors.As(err, &ce) || ce.code != "update_download_failed" {
		return false
	}
	st, statErr := os.Stat(sess.partPath)
	return statErr == nil && st.Mode().IsRegular() && st.Size() > 0
}

func (m *updateManager) failDownload(sess updateDownloadSession, manual bool, err error) (UpdateState, error) {
	keepPartial := shouldPreserveUpdatePart(sess, err)
	if !keepPartial && sess.stagingDir != "" {
		_ = os.RemoveAll(sess.stagingDir)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess.seq != m.opSeq {
		return m.cloneStateLocked(), err
	}
	m.cancel = nil
	if keepPartial {
		m.stagedDir, m.stagedArtifact, m.stagedSHA256 = sess.stagingDir, "", ""
	} else {
		m.removeStagedLocked()
	}
	if !manual || errors.Is(err, context.Canceled) || sess.opCtx.Err() != nil {
		m.resetToAvailableOrIdleLocked(false)
		m.publishLocked()
		return m.cloneStateLocked(), err
	}
	var ce *updateCheckError
	code, msg := "update_download_failed", l10n.TR("core.update.err.download_failed")
	if errors.As(err, &ce) {
		code, msg = ce.code, ce.message
	}
	m.state.DownloadedBytes, m.state.BytesPerSecond = 0, nil
	snap, _ := m.setErrorLocked(code, msg)
	return snap, err
}

func (m *updateManager) cancelUpdate() UpdateState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.State == UpdateApplying || m.applyInFlight {
		return m.cloneStateLocked()
	}
	m.opSeq++
	m.checkSeq = 0
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.removeStagedLocked()
	m.resetToAvailableOrIdleLocked(true)
	m.publishLocked()
	return m.cloneStateLocked()
}
