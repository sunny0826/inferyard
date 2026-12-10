package pages

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/community"
)

type communityUIState struct {
	authLoaded        bool
	authStamp         string
	authStatus        community.AuthStatus
	signingIn         bool
	aggregatesLoaded  bool
	aggregatesFetched bool
	aggregates        []community.AggregateEntry

	shareOpen          bool
	shareEligible      bool
	shareReportRef     string
	shareRunIndex      int
	shareVisibility    string // "public" | "anonymous"
	shareNote          string
	submitting         bool
	submitFeedback     string
	submitFeedbackKind stateKind
	submitDone         bool
}

func currentAuthDiskStamp() string {
	path := community.AuthCredentialsPath()
	info, err := os.Stat(path)
	if err != nil {
		return community.SupabaseURL() + "|missing"
	}
	return fmt.Sprintf("%s|%s|%d|%d", community.SupabaseURL(), path, info.Size(), info.ModTime().UnixNano())
}

func (s *viewState) ensureCommunityAuthLoaded() community.AuthStatus {
	stamp := currentAuthDiskStamp()
	if !s.community.authLoaded || s.community.authStamp != stamp {
		s.community.authStatus = community.CurrentStatus()
		s.community.authStamp = stamp
		s.community.authLoaded = true
	}
	return s.community.authStatus
}

func (s *viewState) startCommunityGitHubSignIn(c *ui.Context) {
	if s.community.signingIn {
		return
	}
	pending, err := community.StartGitHubLogin()
	if err != nil {
		s.enqueueErrorToast(trf(c, "settings.community.toast.auth_failed", "error", err.Error()))
		return
	}
	s.community.signingIn = true
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	loginCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	authFailedMsg := tr(c, "settings.community.toast.auth_failed")
	signedInTmpl := tr(c, "settings.community.toast.signed_in")
	var browserFailed atomic.Bool
	c.OpenURLThen(pending.AuthURL, func(openErr error) {
		if openErr != nil {
			browserFailed.Store(true)
			cancel()
			pending.Close()
			s.updateViewIfActive(func() {
				s.community.signingIn = false
				s.enqueueErrorToast(strings.ReplaceAll(authFailedMsg, "{error}", openErr.Error()))
			})
		}
	})
	go func() {
		defer cancel()
		status, waitErr := pending.Wait(loginCtx, nil)
		if browserFailed.Load() {
			return
		}
		s.updateViewIfActive(func() {
			s.community.signingIn = false
			if waitErr != nil {
				s.enqueueErrorToast(strings.ReplaceAll(authFailedMsg, "{error}", waitErr.Error()))
				return
			}
			s.community.authStatus = status
			s.community.authStamp = currentAuthDiskStamp()
			s.community.authLoaded = true
			s.enqueueStatusToast(strings.ReplaceAll(signedInTmpl, "{login}", status.GitHubLogin))
		})
	}()
}

func (s *viewState) signOutCommunity(c *ui.Context) {
	_ = community.Logout()
	s.community.authStatus = community.CurrentStatus()
	s.community.authStamp = currentAuthDiskStamp()
	s.community.authLoaded = true
	s.enqueueStatusToast(tr(c, "settings.community.toast.signed_out"))
}

func (s *viewState) settingsCommunitySection(c *ui.Context) {
	status := s.ensureCommunityAuthLoaded()
	desc := tr(c, "settings.community.signed_out_desc")
	if status.Authenticated {
		desc = trf(c, "settings.community.signed_in_desc", "login", status.GitHubLogin)
	}
	ui.Column(c.Key("settings-community-section")).FillWidth().MinWidth(0).Transition(siblingPositionTransition(c)).Children(func() {
		groupedSection(c, tr(c, "settings.group.community"), nil, func() {
			cardSettingRow(c, tr(c, "settings.community.row_title"), desc, func() {
				s.settingsCommunityButtons(c, status)
			})
		})
	})
}

func (s *viewState) settingsCommunityButtons(c *ui.Context, status community.AuthStatus) {
	t := tokens(c)
	hWrapCenter(c, t.Density.Row, func() {
		if !status.Authenticated {
			lbl := tr(c, pick(s.community.signingIn, "settings.community.signing_in", "settings.community.sign_in"))
			btn := primaryButton(c, lbl)
			btn.Disabled(s.community.signingIn)
			if !s.community.signingIn && btn.Clicked() {
				s.startCommunityGitHubSignIn(c)
			}
			return
		}
		if inlineButton(c, components.ButtonSecondary, tr(c, "settings.community.open_workspace")).Clicked() {
			c.OpenURLThen(status.WorkspaceURL, nil)
		}
		if inlineButton(c, components.ButtonGhost, tr(c, "settings.community.sign_out")).Clicked() {
			s.signOutCommunity(c)
		}
	})
}

func (s *viewState) ensureCommunityAggregatesLoaded() []community.AggregateEntry {
	if !s.community.aggregatesLoaded {
		s.community.aggregates = community.LoadCachedAggregates()
		s.community.aggregatesLoaded = true
	}
	if s.community.aggregatesFetched {
		return s.community.aggregates
	}
	envURL := strings.TrimSpace(os.Getenv("INFERYARD_SUPABASE_URL"))
	if envURL == "off" || envURL == "disabled" {
		s.community.aggregatesFetched = true
		return s.community.aggregates
	}
	// Avoid hitting production Supabase during headless unit tests unless an explicit URL is set.
	if s.win == nil && envURL == "" {
		return s.community.aggregates
	}
	s.community.aggregatesFetched = true
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		entries, err := community.FetchAggregates(ctx, nil)
		if err != nil {
			return
		}
		s.updateViewIfActive(func() {
			s.community.aggregates = entries
			s.community.aggregatesLoaded = true
		})
	}()
	return s.community.aggregates
}

func (s *viewState) renderDrawerCommunityBenchmarks(c *ui.Context, artifactID, preferredHW string) {
	all := s.ensureCommunityAggregatesLoaded()
	matched := community.AggregatesForArtifact(all, artifactID, preferredHW)
	if len(matched) == 0 {
		return
	}
	t := tokens(c)
	limit := min(len(matched), 4)
	vStack(c.Key("catalog-drawer-community-"+artifactID), t.Density.Tight, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			heading(c, tr(c, "models.catalog.community.heading"), 3)
			ui.Box(c).Grow(1)
			if inlineButton(c, components.ButtonGhost, tr(c, "models.catalog.community.open_board")).Clicked() {
				c.OpenURLThen(community.WebsiteURL()+"/benchmarks", nil)
			}
		})
		for i := range limit {
			renderCommunityAggregateRow(c, matched[i])
		}
	})
}

func renderCommunityAggregateRow(c *ui.Context, row community.AggregateEntry) {
	t := tokens(c)
	speedText := "—"
	if row.MedianTPS != nil {
		speedText = fmt.Sprintf("%.1f tok/s", *row.MedianTPS)
	}
	rateText := ""
	if row.MedianPassRate != nil {
		rateText = fmt.Sprintf(" · %.1f%%", *row.MedianPassRate*100)
	}
	key := fmt.Sprintf("comm-agg-%s-%s-%s-%s", row.ArtifactID, row.HardwareClass, row.Engine, row.ReasoningMode)
	sunkenColumn(c.Key(key), t.Density.Tight, t.Density.Row, 3, func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			ui.Text(c, row.HardwareClass).FontSize(t.Type.Caption).FontWeight(600).TextColor(t.Color.FgPrimary).SingleLine()
			smBadge(c, row.Engine+"/"+row.Backend, stateNeutral, badgeSoft)
			smBadge(c, trf(c, "models.catalog.community.reasoning_tag", "mode", row.ReasoningMode), stateNeutral, badgeOutline)
			ui.Box(c).Grow(1)
			ui.Text(c, speedText+rateText).FontSize(t.Type.ShellDetail).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
		})
		tertiaryCaption(c, fmt.Sprintf("%s@%s · %s", row.Suite, row.BundleVersion, trf(c, "models.catalog.community.samples", "samples", row.SampleCount, "contributors", row.ContributorCount))).SingleLine()
	})
}
