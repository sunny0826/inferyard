//go:build ui_debug && !release

package pages

import (
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const (
	previewAppVersion    = "0.0.17"
	previewUpdateVersion = "0.10.0"
)

func previewUpdateRelease() core.UpdateRelease {
	return core.UpdateRelease{
		Version:      previewUpdateVersion,
		TagName:      "v" + previewUpdateVersion,
		Name:         "v" + previewUpdateVersion,
		Notes:        "## Highlights\n\n- feat(studio): add automatic update discovery and one-click in-app update\n- fix(studio): improve download stability and verification",
		ReleaseURL:   "https://github.com/sunny0826/inferyard/releases/tag/v" + previewUpdateVersion,
		PublishedAt:  "2026-11-24T00:00:00Z",
		AssetName:    "inferyard-studio-v" + previewUpdateVersion + "-darwin-arm64.dmg",
		AssetURL:     "https://github.com/sunny0826/inferyard/releases/download/v" + previewUpdateVersion + "/inferyard-studio-v" + previewUpdateVersion + "-darwin-arm64.dmg",
		AssetSize:    15 << 20,
		ChecksumsURL: "https://github.com/sunny0826/inferyard/releases/download/v" + previewUpdateVersion + "/SHA256SUMS",
	}
}

func previewUpdateAvailable(s *viewState) {
	rel := previewUpdateRelease()
	s.updateDialogOpen = true
	s.updateState = core.UpdateState{
		State: core.UpdateAvailable, CurrentVersion: previewAppVersion,
		Release: &rel, TotalBytes: previewValue(rel.AssetSize), CanSelfUpdate: true,
	}
}

func clearUpdateErrors(st *core.UpdateState) {
	st.ErrorCode, st.ErrorMessage, st.FallbackPath = "", "", ""
}

func (p *previewSession) checkUpdate() {
	s := p.state
	st := s.currentUpdateState()
	if st.State == core.UpdateChecking || st.State == core.UpdateDownloading ||
		st.State == core.UpdateVerifying || st.State == core.UpdateApplying {
		return
	}
	p.cancelEvents("update")
	fail := p.takeFailure()
	st.State, st.ManualCheck = core.UpdateChecking, true
	clearUpdateErrors(&st)
	s.updateState = st
	p.after("update", 400*time.Millisecond, func() {
		if fail {
			s.updateState.State, s.updateState.ErrorCode = core.UpdateError, "update_network_error"
			s.updateState.ErrorMessage = l10n.TR("preview.update.error.network")
			return
		}
		rel := previewUpdateRelease()
		s.updateState.State, s.updateState.Release = core.UpdateAvailable, &rel
		s.updateState.TotalBytes, s.updateState.DownloadedBytes, s.updateState.BytesPerSecond = previewValue(rel.AssetSize), 0, nil
		s.updateState.CanSelfUpdate, s.updateState.SelfUpdateBlock = true, ""
		clearUpdateErrors(&s.updateState)
	})
}

func (p *previewSession) startUpdateDownload(oneClick bool) {
	s := p.state
	if s.updateState.Release == nil {
		return
	}
	p.cancelEvents("update")
	fail := p.takeFailure()
	s.updateState.State, s.updateState.DownloadedBytes = core.UpdateDownloading, 0
	s.updateState.TotalBytes = previewValue(s.updateState.Release.AssetSize)
	s.updateState.BytesPerSecond = previewValue(3.0 * (1 << 20))
	clearUpdateErrors(&s.updateState)
	p.tickUpdateDownload(fail, 1, oneClick)
}

func (p *previewSession) tickUpdateDownload(fail bool, step int, oneClick bool) {
	p.after("update", 500*time.Millisecond, func() {
		s := p.state
		if s.updateState.State != core.UpdateDownloading || s.updateState.Release == nil {
			return
		}
		total := s.updateState.Release.AssetSize
		if total <= 0 {
			total = 15 << 20
		}
		if step < 5 {
			s.updateState.DownloadedBytes, s.updateState.TotalBytes = total*int64(step)/5, previewValue(total)
			s.updateState.BytesPerSecond = previewValue(3.0 * (1 << 20))
			p.tickUpdateDownload(fail, step+1, oneClick)
			return
		}
		s.updateState.State, s.updateState.DownloadedBytes, s.updateState.TotalBytes, s.updateState.BytesPerSecond = core.UpdateVerifying, total, previewValue(total), nil
		p.after("update", 400*time.Millisecond, func() {
			if s.updateState.State != core.UpdateVerifying {
				return
			}
			if fail {
				s.updateState.State, s.updateState.DownloadedBytes, s.updateState.FallbackPath = core.UpdateError, 0, ""
				s.updateState.ErrorCode, s.updateState.ErrorMessage = "update_checksum_mismatch", l10n.TR("preview.update.error.checksum_mismatch")
				return
			}
			s.updateState.State = core.UpdateReadyToApply
			s.updateState.Workloads = s.effectiveUpdateWorkloads()
			if oneClick && !s.updateState.Workloads.Any() {
				p.applyUpdate(false)
			}
		})
	})
}

func (p *previewSession) cancelUpdate() {
	s := p.state
	if s.updateState.State == core.UpdateApplying {
		return
	}
	p.cancelEvents("update")
	s.updateState.DownloadedBytes, s.updateState.BytesPerSecond = 0, nil
	clearUpdateErrors(&s.updateState)
	if s.updateState.Release != nil {
		s.updateState.State, s.updateState.TotalBytes = core.UpdateAvailable, previewValue(s.updateState.Release.AssetSize)
	} else {
		s.updateState.State, s.updateState.TotalBytes = core.UpdateIdle, nil
	}
}

func (p *previewSession) applyUpdate(confirmStop bool) {
	s := p.state
	if s.updateState.State != core.UpdateReadyToApply || s.updateState.Release == nil {
		return
	}
	if workloads := s.effectiveUpdateWorkloads(); workloads.Any() && !confirmStop {
		s.updateState.Workloads, s.updateDialogOpen = workloads, true
		return
	}
	fail := p.takeFailure()
	p.cancelEvents("update")
	s.updateState.State, s.updateState.ErrorCode, s.updateState.ErrorMessage = core.UpdateApplying, "", ""
	p.after("update", 500*time.Millisecond, func() {
		if s.updateState.State != core.UpdateApplying || s.updateState.Release == nil {
			return
		}
		if fail {
			s.updateState.State, s.updateState.ErrorCode = core.UpdateError, "update_path_unwritable"
			s.updateState.ErrorMessage = l10n.TR("preview.update.error.install_dir_unwritable")
			s.updateState.FallbackPath = "/preview/updates/" + s.updateState.Release.AssetName
			s.updateState.CanSelfUpdate, s.updateDialogOpen = false, true
			return
		}
		ver := s.updateState.Release.Version
		s.updateState = core.UpdateState{State: core.UpdateUpToDate, CurrentVersion: ver, CanSelfUpdate: true}
		if s.ready.CLI.Status != "not_found" {
			s.ready.CLI.Status, s.ready.CLI.Version = "ok", previewValue(ver)
		}
		s.envState, s.updateDialogOpen = core.EnvironmentState{Seq: s.envState.Seq + 1, Phase: core.EnvPhaseReady, TargetVersion: ver}, false
		s.enqueueStatusToast(l10n.TRf("preview.update.toast.completed", "version", ver))
	})
}

func (p *previewSession) retryUpdate() {
	s := p.state
	if s.updateState.Release != nil && s.updateState.Release.AssetURL != "" &&
		s.updateState.ErrorCode != "update_network_error" && s.updateState.ErrorCode != "update_check_failed" {
		p.startUpdateDownload(true)
		return
	}
	p.checkUpdate()
}
