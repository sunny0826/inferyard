package core

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"inferyard/studio/internal/l10n"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	updateProgressInterval = 250 * time.Millisecond
	updateDownloadTimeout  = 15 * time.Minute
	updateVerifyTimeout    = 30 * time.Second
)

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
	m.mu.Lock()
	if m.applyInFlight {
		snap := m.cloneStateLocked()
		m.mu.Unlock()
		return snap, newUpdateErr("update_busy", "core.update.err.busy")
	}
	if expectedSeq != 0 && (m.state.Seq != expectedSeq || m.state.State != UpdateAvailable) {
		snap := m.cloneStateLocked()
		m.mu.Unlock()
		return snap, nil
	}
	if m.state.State == UpdateReadyToApply && m.stagedArtifact != "" {
		if st, err := os.Stat(m.stagedArtifact); err == nil && st.Mode().IsRegular() {
			snap := m.cloneStateLocked()
			m.mu.Unlock()
			return snap, nil
		}
	}
	switch m.state.State {
	case UpdateChecking, UpdateDownloading, UpdateVerifying, UpdateApplying:
		snap := m.cloneStateLocked()
		m.mu.Unlock()
		return snap, newUpdateErr("update_busy", "core.update.err.busy")
	}
	if m.state.Release == nil {
		snap := m.cloneStateLocked()
		m.mu.Unlock()
		return snap, newUpdateErr("update_not_available", "core.update.err.not_available")
	}
	rel := *m.state.Release
	if rel.AssetName == "" || !validateUpdateURL(rel.AssetURL, m.opts.AllowInsecureHTTP) {
		snap, err := m.setErrorLocked("update_asset_missing", l10n.TR("core.update.err.asset_missing"))
		m.mu.Unlock()
		return snap, err
	}
	if !validateUpdateURL(rel.ChecksumsURL, m.opts.AllowInsecureHTTP) {
		snap, err := m.setErrorLocked("update_checksums_missing", l10n.TR("core.update.err.checksums_missing"))
		m.mu.Unlock()
		return snap, err
	}

	if manual {
		m.userCancelledVersion = ""
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.removeStagedLocked()
	m.opSeq++
	m.checkSeq = 0
	seq := m.opSeq
	opCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	currentVer := m.currentVersionLocked()
	m.state.State, m.state.DownloadedBytes, m.state.TotalBytes = UpdateDownloading, 0, optPositiveInt64(rel.AssetSize)
	m.state.BytesPerSecond, m.state.ErrorCode, m.state.ErrorMessage = nil, "", ""
	m.publishLocked()
	m.mu.Unlock()
	defer cancel()

	proxy := m.proxy()
	baseDir, err := m.stagingBaseDir()
	if err != nil {
		return m.failDownload(seq, opCtx, "", manual, newUpdateErr("update_staging_failed", "core.update.err.staging_dir_failed", err))
	}
	stagingDir, err := os.MkdirTemp(baseDir, "update-v"+rel.Version+"-*")
	if err != nil {
		return m.failDownload(seq, opCtx, "", manual, newUpdateErr("update_staging_failed", "core.update.err.staging_dir_failed", err))
	}

	m.mu.Lock()
	if seq != m.opSeq {
		snap := m.cloneStateLocked()
		m.mu.Unlock()
		_ = os.RemoveAll(stagingDir)
		return snap, context.Canceled
	}
	m.stagedDir = stagingDir
	m.mu.Unlock()

	partPath, finalPath := filepath.Join(stagingDir, rel.AssetName+".part"), filepath.Join(stagingDir, rel.AssetName)
	downloaded, actualSum, dlErr := m.streamDownloadArtifact(opCtx, seq, rel, currentVer, proxy, partPath)
	if dlErr != nil {
		return m.failDownload(seq, opCtx, stagingDir, manual, dlErr)
	}

	m.mu.Lock()
	if seq != m.opSeq {
		snap := m.cloneStateLocked()
		m.mu.Unlock()
		_ = os.RemoveAll(stagingDir)
		return snap, context.Canceled
	}
	m.state.State, m.state.DownloadedBytes, m.state.BytesPerSecond = UpdateVerifying, downloaded, nil
	if downloaded > 0 {
		m.state.TotalBytes = ptr(downloaded)
	}
	m.publishLocked()
	m.mu.Unlock()

	expectedHex, err := m.verifyArtifactChecksum(opCtx, rel, currentVer, proxy, actualSum)
	if err != nil {
		return m.failDownload(seq, opCtx, stagingDir, manual, err)
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		return m.failDownload(seq, opCtx, stagingDir, manual, newUpdateErr("update_staging_failed", "core.update.err.staging_finalize_failed", err))
	}

	var workloads UpdateActiveWorkloads
	if m.service != nil {
		workloads = m.service.ActiveUpdateWorkloads()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if seq != m.opSeq {
		_ = os.RemoveAll(stagingDir)
		return m.cloneStateLocked(), context.Canceled
	}
	m.cancel, m.stagedArtifact, m.stagedSHA256 = nil, finalPath, expectedHex
	m.state.State, m.state.DownloadedBytes, m.state.TotalBytes = UpdateReadyToApply, downloaded, ptr(downloaded)
	m.state.BytesPerSecond, m.state.ErrorCode, m.state.ErrorMessage, m.state.Workloads = nil, "", "", workloads
	m.publishLocked()
	return m.cloneStateLocked(), nil
}

func (m *updateManager) doUpdateGET(ctx context.Context, rawURL, currentVer, proxy string, timeout time.Duration, errCode, reqKey, netKey, statusKey string) (*http.Response, error) {
	client, err := m.httpClient(proxy, timeout)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, newUpdateErr(errCode, reqKey, err)
	}
	req.Header.Set("User-Agent", "InferYard-Studio/"+strings.TrimPrefix(currentVer, "v"))
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return nil, context.Canceled
		}
		return nil, newUpdateErr(errCode, netKey, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, &updateCheckError{code: errCode, message: l10n.TRf(statusKey, "status", strconv.Itoa(resp.StatusCode))}
	}
	return resp, nil
}

func (m *updateManager) streamDownloadArtifact(ctx context.Context, seq uint64, rel UpdateRelease, currentVer, proxy, partPath string) (int64, string, error) {
	resp, err := m.doUpdateGET(ctx, rel.AssetURL, currentVer, proxy, updateDownloadTimeout,
		"update_download_failed", "core.update.err.download_request_failed", "core.update.err.download_network_failed", "core.update.err.download_http_status")
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	totalBytes := optPositiveInt64(cmp.Or(max(resp.ContentLength, 0), rel.AssetSize))
	if totalBytes != nil {
		m.mu.Lock()
		if seq == m.opSeq {
			m.state.TotalBytes = totalBytes
			m.publishLocked()
		}
		m.mu.Unlock()
	}

	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, "", newUpdateErr("update_staging_failed", "core.update.err.temp_file_open_failed", err)
	}
	defer f.Close()

	hasher, buf := sha256.New(), make([]byte, 32*1024)
	var downloaded int64
	started := time.Now()
	lastEmit := started
	for {
		if ctx.Err() != nil {
			return downloaded, "", context.Canceled
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := f.Write(buf[:n]); writeErr != nil {
				return downloaded, "", newUpdateErr("update_staging_failed", "core.update.err.temp_file_write_failed", writeErr)
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
			if nowTime := time.Now(); nowTime.Sub(lastEmit) >= updateProgressInterval {
				var rate *float64
				if elapsed := nowTime.Sub(started).Seconds(); elapsed > 0.05 {
					rate = ptr(float64(downloaded) / elapsed)
				}
				m.mu.Lock()
				if seq == m.opSeq {
					m.state.DownloadedBytes, m.state.BytesPerSecond = downloaded, rate
					if totalBytes != nil {
						m.state.TotalBytes = ptr(*totalBytes)
					}
					m.publishLocked()
				}
				m.mu.Unlock()
				lastEmit = nowTime
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			if errors.Is(readErr, context.Canceled) || ctx.Err() != nil {
				return downloaded, "", context.Canceled
			}
			return downloaded, "", newUpdateErr("update_download_failed", "core.update.err.download_interrupted", readErr)
		}
	}
	if err := f.Sync(); err != nil {
		return downloaded, "", newUpdateErr("update_staging_failed", "core.update.err.temp_file_sync_failed", err)
	}
	return downloaded, hex.EncodeToString(hasher.Sum(nil)), nil
}

func (m *updateManager) verifyArtifactChecksum(ctx context.Context, rel UpdateRelease, currentVer, proxy, actualHex string) (string, error) {
	resp, err := m.doUpdateGET(ctx, rel.ChecksumsURL, currentVer, proxy, updateVerifyTimeout,
		"update_verify_failed", "core.update.err.verify_request_failed", "core.update.err.verify_download_failed", "core.update.err.verify_http_status")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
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
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(actualHex)), []byte(expectedHex)) != 1 {
		return "", newUpdateErr("update_checksum_mismatch", "core.update.err.download_checksum_mismatch")
	}
	return expectedHex, nil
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

func (m *updateManager) failDownload(seq uint64, ctx context.Context, stagingDir string, manual bool, err error) (UpdateState, error) {
	if stagingDir != "" {
		_ = os.RemoveAll(stagingDir)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if seq != m.opSeq {
		return m.cloneStateLocked(), err
	}
	m.cancel = nil
	m.removeStagedLocked()
	if !manual || errors.Is(err, context.Canceled) || ctx.Err() != nil {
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
