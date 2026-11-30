package pages

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

var openUpdatePathFunc = core.OpenPathInOS

func (s *viewState) applyUpdateState(next core.UpdateState) {
	if next.State == "" {
		return
	}
	if s.updateState.State == "" || next.Seq >= s.updateState.Seq {
		s.updateState = next
	}
}

func (s *viewState) triggerUpdateCheck() {
	if s.updateRPCBusy {
		return
	}
	s.updateReadyPromptDismissedVersion = ""
	if s.simulate(previewUpdateCheck{}) {
		return
	}
	checkFn := s.updateCheckFn
	if checkFn == nil && s.service != nil {
		checkFn = s.service.CheckForUpdate
	}
	if checkFn == nil {
		return
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.updateRPCBusy = true
	go func() {
		st, _ := checkFn(ctx)
		s.runOnUI(func() {
			s.updateRPCBusy = false
			s.applyUpdateState(st)
		})
	}()
}

func (s *viewState) triggerUpdateStart() {
	s.updateReadyPromptDismissedVersion = ""
	if s.simulate(previewUpdateStart{}) {
		return
	}
	startFn := s.updateStartFn
	if startFn == nil && s.service != nil {
		startFn = s.service.StartOneClickUpdate
	}
	if startFn != nil {
		startFn()
	}
}

func (s *viewState) triggerUpdateCancel() {
	if s.simulate(previewUpdateCancel{}) {
		return
	}
	cancelFn := s.updateCancelFn
	if cancelFn == nil && s.service != nil {
		cancelFn = s.service.CancelUpdate
	}
	if cancelFn != nil {
		s.applyUpdateState(cancelFn())
	}
}

func (s *viewState) triggerUpdateApply(confirmStop bool) {
	if s.updateRPCBusy {
		return
	}
	if s.simulate(previewUpdateApply{confirmStopWorkloads: confirmStop}) {
		return
	}
	applyFn := s.updateApplyFn
	if applyFn == nil && s.service != nil {
		applyFn = s.service.ApplyUpdate
	}
	if applyFn == nil {
		return
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.updateRPCBusy = true
	go func() {
		st, err := applyFn(ctx, confirmStop)
		s.runOnUI(func() {
			s.updateRPCBusy = false
			s.applyUpdateState(st)
			if errors.Is(err, core.ErrUpdateWorkloadActive) || st.State == core.UpdateError {
				s.updateDialogOpen = true
			}
		})
	}()
}

func (s *viewState) triggerUpdateRetry() {
	if s.updateRPCBusy {
		return
	}
	if s.simulate(previewUpdateRetry{}) {
		return
	}
	st := s.currentUpdateState()
	if st.Release != nil && st.Release.AssetURL != "" && st.Release.ChecksumsURL != "" && !isUpdateCheckError(st.ErrorCode) {
		s.triggerUpdateStart()
		return
	}
	s.triggerUpdateCheck()
}

func (s *viewState) openUpdateURL(c *ui.Context, rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "update.toast.release_opened_preview"))
		return
	}
	c.OpenURLThen(rawURL, func(err error) {
		if err != nil {
			s.enqueueStatusToast(l10n.TR("update.toast.release_open_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("update.toast.release_opened"))
	})
}

func (s *viewState) openUpdatePath(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(l10n.TR("update.toast.package_opened_preview"))
		return
	}
	if err := openUpdatePathFunc(path); err != nil {
		s.enqueueStatusToast(l10n.TR("update.toast.package_open_failed"))
		return
	}
	s.enqueueStatusToast(l10n.TR("update.toast.package_opened"))
}
