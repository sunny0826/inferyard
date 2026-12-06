package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func renderContentWithHeader(s *viewState, width, height int, headerHeight *float32) *ui.Tester {
	return testUI(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		*headerHeight = sidebar.HeaderHeight(c)
		ui.Box(c).Fill().Children(func() {
			s.contentView(c)
			ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
				AlignItems(ui.Center).Padding(6, 16, 6, 16).Children(func() {
				s.shellContentTitle(c, nil)
			})
		})
	}, width, height)
}

func TestDrawerTitleHasNoHeaderHeightTopGap(t *testing.T) {
	open := true
	const title = "Drawer Header Alignment"
	var headerHeight float32
	var cardPad float32

	tt := testUI(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		headerHeight = sidebar.HeaderHeight(c)
		cardPad = tokens(c).Card.Padding
		drawer(c, &open, drawerOptions{
			Label: title,
			Title: title,
		}, func(_ ui.Element) {
			ui.Text(c, "Body")
		})
	}, 1120, 800)

	rect, ok := tt.Find(title)
	if !ok {
		t.Fatalf("drawer title %q not found", title)
	}
	if rect.Y >= headerHeight {
		t.Fatalf("drawer title Y = %.1f, expected less than header height %.1f (card padding %.1f)", rect.Y, headerHeight, cardPad)
	}
	maxExpectedY := cardPad + 16
	if rect.Y > maxExpectedY {
		t.Fatalf("drawer title Y = %.1f, expected <= %.1f", rect.Y, maxExpectedY)
	}
}

func TestMainHeaderContainsTitleAndActionButtons(t *testing.T) {
	cases := []struct {
		name     string
		setup    func() *viewState
		title    string
		actions  []string
		bodyText string
	}{
		{
			name:     "services",
			setup:    func() *viewState { return readyState("services") },
			title:    l10n.TR("services.page.title"),
			actions:  []string{l10n.TR("services.page.action.start_model")},
			bodyText: l10n.TR("services.section.managed"),
		},
		{
			name:    "overview",
			setup:   func() *viewState { return readyState("overview") },
			title:   l10n.TR("overview.page.title"),
			actions: []string{l10n.TR("downloads.starter.redetect"), l10n.TR("services.page.action.start_model")},
		},
		{
			name:     "models",
			setup:    func() *viewState { return readyState("models") },
			title:    l10n.TR("models.page.title"),
			actions:  []string{l10n.TR("models.action.rescan"), l10n.TR("downloads.page.settings")},
			bodyText: l10n.TR("models.section.installed_models"),
		},
		{
			name:     "engines",
			setup:    func() *viewState { return readyState("engines") },
			title:    l10n.TR("engines.page.title"),
			actions:  []string{l10n.TR("models.action.rescan"), l10n.TR("downloads.page.settings")},
			bodyText: l10n.TR("models.section.installed_engines"),
		},
		{
			name:     "benchmarks",
			setup:    func() *viewState { return readyState("benchmarks") },
			title:    l10n.TR("benchmarks.page.title"),
			actions:  []string{l10n.TR("benchmarks.action.new")},
			bodyText: l10n.TR("benchmarks.tab.tasks"),
		},
		{
			name:     "reports",
			setup:    func() *viewState { return readyState("reports") },
			title:    l10n.TR("reports.title"),
			actions:  []string{l10n.TR("nodes.compare.action"), l10n.TR("reports.action.create_from_history")},
			bodyText: l10n.TR("reports.tab.reports"),
		},
		{
			name:     "settings",
			setup:    func() *viewState { return readyState("settings") },
			title:    l10n.TR("nav.settings"),
			bodyText: l10n.TR("settings.tab.general"),
		},
		{
			name: "sweep_result",
			setup: func() *viewState {
				s := sweepLauncherState()
				rec := sweepResultFixture()
				rec.State = core.SweepStateRunning
				s.sweeps = []core.SweepRecord{rec}
				s.selected = "benchmarks"
				s.sweepResultUI().openedID = rec.ID
				return s
			},
			title:   sweepRecordTitle(sweepResultFixture()),
			actions: []string{l10n.TR("sweep.action.cancel")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.setup()
			var headerHeight float32
			tt := renderContentWithHeader(s, 1120, 800, &headerHeight)

			titleInfo, ok := tt.AccessByRole(ui.RoleHeading, tc.title)
			if !ok {
				t.Fatalf("header heading %q not found", tc.title)
			}
			titleRect := titleInfo.Bounds
			if titleRect.Y < 0 || titleRect.Y+titleRect.H > headerHeight {
				t.Fatalf("title %q rect = %+v, expected inside header [0, %.1f]", tc.title, titleRect, headerHeight)
			}
			if titleRect.X != 24 {
				t.Fatalf("title %q X = %.1f, expected 24.0 (aligned with Density.Page)", tc.title, titleRect.X)
			}
			for i, action := range tc.actions {
				btnRect, ok := tt.Find(action)
				if !ok {
					t.Fatalf("header action %q not found", action)
				}
				if btnRect.Y < 0 || btnRect.Y+btnRect.H > headerHeight {
					t.Fatalf("action %q rect = %+v, expected inside header [0, %.1f]", action, btnRect, headerHeight)
				}
				if btnRect.X < titleRect.X+titleRect.W {
					t.Fatalf("action %q (%+v) overlaps title %q (%+v)", action, btnRect, tc.title, titleRect)
				}
				if i == len(tc.actions)-1 && btnRect.X+btnRect.W != 1120-24 {
					t.Fatalf("rightmost action %q right edge = %.1f, expected %.1f (aligned with Density.Page)", action, btnRect.X+btnRect.W, float32(1120-24))
				}
			}
			if tc.bodyText != "" {
				bodyRect, ok := tt.Find(tc.bodyText)
				if !ok {
					t.Fatalf("body text %q not found", tc.bodyText)
				}
				if bodyRect.Y < headerHeight {
					t.Fatalf("body text %q Y = %.1f, expected >= headerHeight %.1f", tc.bodyText, bodyRect.Y, headerHeight)
				}
			}

			bodyOnly := testUI(func(c *ui.Context) {
				c.SetTheme(studioTheme(c))
				s.contentView(c)
			}, 1120, 800)
			for _, node := range bodyOnly.AccessAll() {
				if node.Role == ui.RoleHeading && node.Level == 1 {
					t.Fatalf("contentView duplicated H1 heading %q inside scroll body", node.Name)
				}
			}
		})
	}
}

func TestMainHeaderIconButtonsTriggerActions(t *testing.T) {
	s := readyState("models")
	var headerHeight float32
	tt := renderContentWithHeader(s, 1120, 800, &headerHeight)

	click(t, tt, l10n.TR("downloads.page.settings"))
	if canonicalPageID(s.selected) != "settings" {
		t.Fatalf("clicking models header settings icon selected %q, want settings", s.selected)
	}

	s.selected = "reports"
	tt.Frame()
	click(t, tt, l10n.TR("reports.action.create_from_history"))
	if !s.reportDialogOpen {
		t.Fatal("clicking reports header create icon did not open reportDialogOpen")
	}
}

func TestMainHeaderFitsAllFontSizesAndNarrowWidth(t *testing.T) {
	prevFontSize := activeFontSize()
	t.Cleanup(func() { setActiveFontSize(prevFontSize) })

	for _, spec := range studioFontSizeSpecs {
		setActiveFontSize(spec.id)
		for _, width := range []int{800, 1120} {
			s := sweepLauncherState()
			rec := sweepResultFixture()
			rec.Base.Model = "qwen3-235b-a22b-instruct-q4_k_m-very-long-model-name.gguf"
			rec.State = core.SweepStateRunning
			s.sweeps = []core.SweepRecord{rec}
			s.selected = "benchmarks"
			s.sweepResultUI().openedID = rec.ID

			var headerHeight float32
			tt := renderContentWithHeader(s, width, 600, &headerHeight)

			title := sweepRecordTitle(rec)
			titleRect, ok := tt.Find(title)
			if !ok {
				t.Fatalf("font=%s width=%d: sweep title not found", spec.id, width)
			}
			if titleRect.Y < 0 || titleRect.Y+titleRect.H > headerHeight {
				t.Fatalf("font=%s width=%d: title %+v clipped outside header [0, %.1f]", spec.id, width, titleRect, headerHeight)
			}
			cancelLabel := l10n.TR("sweep.action.cancel")
			btnRect, ok := tt.Find(cancelLabel)
			if !ok {
				t.Fatalf("font=%s width=%d: cancel button not found", spec.id, width)
			}
			if btnRect.Y < 0 || btnRect.Y+btnRect.H > headerHeight || btnRect.X+btnRect.W > float32(width) {
				t.Fatalf("font=%s width=%d: cancel button %+v clipped outside [0..%d, 0..%.1f]", spec.id, width, btnRect, width, headerHeight)
			}
			if btnRect.X < titleRect.X+titleRect.W {
				t.Fatalf("font=%s width=%d: cancel button %+v overlaps title %+v", spec.id, width, btnRect, titleRect)
			}
		}
	}
}

func TestMainHeaderCompactToolbarAndSummaryBadges(t *testing.T) {
	prevFontSize := activeFontSize()
	t.Cleanup(func() { setActiveFontSize(prevFontSize) })
	setActiveFontSize(core.FontSizeDefault)

	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Base.Model = "Qwen3-235B-A22B-Instruct-2507-Q4_K_M.gguf"
	rec.State = core.SweepStateRunning
	s.sweeps = []core.SweepRecord{rec}
	s.selected = "benchmarks"
	r := s.sweepResultUI()
	r.openedID = rec.ID
	if r.staleIDs == nil {
		r.staleIDs = map[string]bool{}
	}
	r.staleIDs[rec.ID] = true

	var headerHeight float32
	tt := renderContentWithHeader(s, 1120, 600, &headerHeight)

	titleInfo, ok := tt.AccessByRole(ui.RoleHeading, sweepRecordTitle(rec))
	if !ok {
		t.Fatal("sweep header title not found")
	}
	if titleInfo.Bounds.H > 24 {
		t.Fatalf("header title height = %.1f, expected compact toolbar heading <= 24.0", titleInfo.Bounds.H)
	}
	cancelRect, ok := tt.Find(l10n.TR("sweep.action.cancel"))
	if !ok {
		t.Fatal("cancel button not found")
	}
	if cancelRect.H != 28 {
		t.Fatalf("header toolbar button height = %.1f, want 28.0", cancelRect.H)
	}
	if cancelRect.Y < 9 || headerHeight-(cancelRect.Y+cancelRect.H) < 9 {
		t.Fatalf("header toolbar button %+v lacks top/bottom breathing room in %.1fpx header", cancelRect, headerHeight)
	}
	staleRect, ok := tt.Find(l10n.TR("sweep.result.stale"))
	if !ok {
		t.Fatal("sweep stale badge not found")
	}
	if staleRect.Y < headerHeight {
		t.Fatalf("sweep stale badge %+v remained inside header [0, %.1f], expected in summary card below header", staleRect, headerHeight)
	}
}
