package pages

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/internal/analysis"
	"inferyard/internal/community"
	"inferyard/studio/internal/core"
)

func (s *viewState) syncShareStateForReport(report *reportViewState, run core.ReportRun) {
	if s.community.shareReportRef == report.reference && s.community.shareRunIndex == report.run {
		return
	}
	s.community.shareReportRef = report.reference
	s.community.shareRunIndex = report.run
	runDir := resolveLocalRunDirForReport(report, run)
	_, err := community.ManifestSHA256(runDir)
	s.community.shareEligible = !run.Diagnostic && err == nil
	s.community.shareSVGCount = shareableSVGCount(run)
	s.community.shareOpen = false
	s.community.shareVisibility = "public"
	s.community.shareNote = ""
	s.community.submitting = false
	s.community.submitFeedback = ""
	s.community.submitDone = false
}

func (s *viewState) renderReportCommunityShare(c *ui.Context, report *reportViewState, run core.ReportRun) {
	s.syncShareStateForReport(report, run)
	if !s.community.shareEligible {
		return
	}
	t := tokens(c)
	ui.Column(c.Key("report-community-share")).FillWidth().Gap(t.Density.Row).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if inlineButton(c, components.ButtonSecondary, tr(c, "reports.community.share_button")).Clicked() {
				s.community.shareOpen = !s.community.shareOpen
			}
			if s.community.submitDone {
				if inlineButton(c, components.ButtonGhost, tr(c, "reports.community.open_me")).Clicked() {
					c.OpenURLThen(community.WebsiteURL()+"/me", nil)
				}
			}
		})
		if s.community.shareOpen {
			s.renderReportSharePanel(c, report, run)
		}
	})
}

func (s *viewState) renderReportSharePanel(c *ui.Context, report *reportViewState, run core.ReportRun) {
	t := tokens(c)
	status := s.ensureCommunityAuthLoaded()
	if s.community.shareVisibility == "" {
		s.community.shareVisibility = "public"
	}
	sunkenColumn(c.Key("report-share-panel"), t.Density.Stack, t.Density.Stack, t.Density.Row, func() {
		heading(c, tr(c, "reports.community.heading"), 3)
		if s.community.shareSVGCount > 0 {
			secondaryCaption(c, trf(c, "reports.community.includes_svg", "count", strconv.Itoa(s.community.shareSVGCount)))
		}
		visOpts := []components.NativeSelectOption[string]{
			{Value: "public", Label: tr(c, "reports.community.visibility_public")},
			{Value: "anonymous", Label: tr(c, "reports.community.visibility_anonymous")},
		}
		hWrapCenter(c, t.Density.Row, func() {
			secondaryCaption(c, tr(c, "reports.community.visibility_label"))
			segmentedControl(c, tr(c, "reports.community.visibility_label"), &s.community.shareVisibility, visOpts)
		})
		ui.TextInput(c.Key("report-share-note"), &s.community.shareNote).
			Placeholder(tr(c, "reports.community.note_placeholder")).
			FillWidth()
		hWrapCenter(c, t.Density.Row, func() {
			if !status.Authenticated {
				if primaryButton(c, tr(c, "reports.community.sign_in_first")).Clicked() {
					s.startCommunityGitHubSignIn(c)
				}
				return
			}
			lbl := tr(c, pick(s.community.submitting, "reports.community.submitting", "reports.community.submit"))
			btn := primaryButton(c, lbl)
			btn.Disabled(s.community.submitting)
			if !s.community.submitting && btn.Clicked() {
				s.submitOpenedReportToCommunity(c, report, run, status.UserID)
			}
		})
		if s.community.submitFeedback != "" {
			compactNotice(c, s.community.submitFeedbackKind, s.community.submitFeedback)
		}
	})
}

func (s *viewState) submitOpenedReportToCommunity(c *ui.Context, report *reportViewState, run core.ReportRun, expectedUserID string) {
	payload, err := buildSubmissionFromReportRun(report, run, s.community.shareVisibility, s.community.shareNote)
	if err != nil {
		s.community.submitFeedback = trf(c, "reports.community.status_failed", "error", err.Error())
		s.community.submitFeedbackKind = stateDanger
		return
	}
	s.community.submitting = true
	s.community.submitFeedback = ""
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	failedTmpl := tr(c, "reports.community.status_failed")
	dupTmpl := tr(c, "reports.community.status_duplicate")
	createdTmpl := tr(c, "reports.community.status_created")
	go func() {
		res, submitErr := community.SubmitPayloadForUser(ctx, expectedUserID, payload, nil)
		s.updateViewIfActive(func() {
			s.community.submitting = false
			s.community.authStatus = community.CurrentStatus()
			s.community.authStamp = currentAuthDiskStamp()
			s.community.authLoaded = true
			if submitErr != nil {
				s.community.submitFeedback = strings.ReplaceAll(failedTmpl, "{error}", submitErr.Error())
				s.community.submitFeedbackKind = stateDanger
				return
			}
			s.community.submitDone = true
			s.community.submitFeedbackKind = stateSuccess
			if res.Outcome == "duplicate" {
				s.community.submitFeedback = strings.ReplaceAll(dupTmpl, "{status}", res.Status)
			} else {
				s.community.submitFeedback = strings.ReplaceAll(createdTmpl, "{status}", res.Status)
			}
		})
	}()
}

func shareableSVGCount(run core.ReportRun) int {
	outputs := make([]analysis.SVGRequestOutput, 0, len(run.SVGOutputs))
	for _, item := range run.SVGOutputs {
		outputs = append(outputs, analysis.SVGRequestOutput{CaseID: item.CaseID, Status: item.Status, SVG: item.SVG, Bytes: int(item.Bytes)})
	}
	return community.ShareableSVGCount(run.Facets.BundleLabel, outputs)
}
