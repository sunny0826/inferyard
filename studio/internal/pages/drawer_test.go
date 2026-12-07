package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestDrawerTitleHasNoHeaderHeightTopGap(t *testing.T) {
	open := true
	const title = "Drawer Header Alignment"
	var headerHeight, cardPad float32
	tt := testUI(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		headerHeight, cardPad = sidebar.HeaderHeight(c), tokens(c).Card.Padding
		drawer(c, &open, drawerOptions{Label: title, Title: title}, func(ui.Element) { ui.Text(c, "Body") })
	}, 1120, 800)
	rect := requireFind(t, tt, title)
	if rect.Y >= headerHeight || rect.Y > cardPad+16 {
		t.Fatalf("drawer title Y = %.1f, expected < %.1f and <= %.1f", rect.Y, headerHeight, cardPad+16)
	}
}

func TestMainHeaderContainsTitleAndActionButtons(t *testing.T) {
	for _, tc := range []struct {
		name     string
		setup    func() *viewState
		title    string
		actions  []string
		bodyText string
	}{
		{"services", func() *viewState { return readyState("services") }, l10n.TR("nav.services"), []string{l10n.TR("common.action.start_model")}, l10n.TR("services.section.managed")},
		{"overview", func() *viewState { return readyState("overview") }, l10n.TR("nav.overview"), []string{l10n.TR("downloads.starter.redetect"), l10n.TR("common.action.start_model")}, ""},
		{"models", func() *viewState { return readyState("models") }, l10n.TR("nav.models"), []string{l10n.TR("models.action.rescan"), l10n.TR("downloads.page.settings")}, l10n.TR("models.section.installed_models")},
		{"engines", func() *viewState { return readyState("engines") }, l10n.TR("nav.engines"), []string{l10n.TR("models.action.rescan"), l10n.TR("downloads.page.settings")}, l10n.TR("models.section.installed_engines")},
		{"benchmarks", func() *viewState { return readyState("benchmarks") }, l10n.TR("nav.benchmarks"), []string{l10n.TR("benchmarks.action.new")}, l10n.TR("benchmarks.tab.tasks")},
		{"reports", func() *viewState { return readyState("reports") }, l10n.TR("nav.reports"), []string{l10n.TR("nodes.compare.action"), l10n.TR("reports.action.create_from_history")}, l10n.TR("reports.tab.reports")},
		{"settings", func() *viewState { return readyState("settings") }, l10n.TR("nav.settings"), nil, l10n.TR("settings.tab.general")},
		{
			name: "sweep_result",
			setup: func() *viewState {
				s := sweepLauncherState()
				rec := sweepResultFixture()
				rec.State = core.SweepStateRunning
				s.sweeps, s.selected = []core.SweepRecord{rec}, "benchmarks"
				s.sweepResultUI().openedID = rec.ID
				return s
			},
			title: sweepRecordTitle(sweepResultFixture()), actions: []string{l10n.TR("sweep.action.cancel")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.setup()
			var headerHeight float32
			tt := renderContentWithHeader(s, 1120, 800, &headerHeight)
			titleRect := requireRole(t, tt, ui.RoleHeading, tc.title).Bounds
			if titleRect.Y < 0 || titleRect.Y+titleRect.H > headerHeight || titleRect.X != 24 {
				t.Fatalf("title %q rect = %+v, want inside [0, %.1f] at X=24", tc.title, titleRect, headerHeight)
			}
			for i, action := range tc.actions {
				btnRect := requireFind(t, tt, action)
				if btnRect.Y < 0 || btnRect.Y+btnRect.H > headerHeight || btnRect.X < titleRect.X+titleRect.W {
					t.Fatalf("action %q (%+v) clipped or overlaps title %+v", action, btnRect, titleRect)
				}
				if i == len(tc.actions)-1 && btnRect.X+btnRect.W != 1120-24 {
					t.Fatalf("rightmost action %q right edge = %.1f, want %.1f", action, btnRect.X+btnRect.W, float32(1120-24))
				}
			}
			if tc.bodyText != "" {
				if bodyRect := requireFind(t, tt, tc.bodyText); bodyRect.Y < headerHeight {
					t.Fatalf("body text %q Y = %.1f < headerHeight %.1f", tc.bodyText, bodyRect.Y, headerHeight)
				}
			}
			bodyOnly := testUI(func(c *ui.Context) { c.SetTheme(studioTheme(c)); s.contentView(c) }, 1120, 800)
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
		t.Fatalf("clicking settings icon selected %q, want settings", s.selected)
	}
	s.selected = "reports"
	tt.Frame()
	click(t, tt, l10n.TR("reports.action.create_from_history"))
	if !s.reportDialogOpen {
		t.Fatal("clicking create icon did not open reportDialogOpen")
	}
}

func TestMainHeaderFitsAllFontSizesAndNarrowWidth(t *testing.T) {
	setTestFontSize(t, "")
	for _, spec := range studioFontSizeSpecs() {
		setActiveFontSize(spec.ID)
		for _, width := range []int{800, 1120} {
			s := sweepLauncherState()
			rec := sweepResultFixture()
			rec.Base.Model = "qwen3-235b-a22b-instruct-q4_k_m-very-long-model-name.gguf"
			rec.State = core.SweepStateRunning
			s.sweeps, s.selected = []core.SweepRecord{rec}, "benchmarks"
			s.sweepResultUI().openedID = rec.ID

			var headerHeight float32
			tt := renderContentWithHeader(s, width, 600, &headerHeight)
			titleRect := requireFind(t, tt, sweepRecordTitle(rec))
			btnRect := requireFind(t, tt, l10n.TR("sweep.action.cancel"))
			if titleRect.Y < 0 || titleRect.Y+titleRect.H > headerHeight {
				t.Fatalf("font=%s width=%d: title %+v clipped outside [0, %.1f]", spec.ID, width, titleRect, headerHeight)
			}
			if btnRect.Y < 0 || btnRect.Y+btnRect.H > headerHeight || btnRect.X+btnRect.W > float32(width) || btnRect.X < titleRect.X+titleRect.W {
				t.Fatalf("font=%s width=%d: cancel %+v clipped or overlaps title %+v", spec.ID, width, btnRect, titleRect)
			}
		}
	}
}

func TestMainHeaderCompactToolbarAndSummaryBadges(t *testing.T) {
	setTestFontSize(t, core.FontSizeDefault)
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Base.Model, rec.State = "Qwen3-235B-A22B-Instruct-2507-Q4_K_M.gguf", core.SweepStateRunning
	s.sweeps, s.selected = []core.SweepRecord{rec}, "benchmarks"
	r := s.sweepResultUI()
	r.openedID = rec.ID
	if r.staleIDs == nil {
		r.staleIDs = map[string]bool{}
	}
	r.staleIDs[rec.ID] = true

	var headerHeight float32
	tt := renderContentWithHeader(s, 1120, 600, &headerHeight)
	if titleInfo := requireRole(t, tt, ui.RoleHeading, sweepRecordTitle(rec)); titleInfo.Bounds.H > 24 {
		t.Fatalf("header title height = %.1f, want <= 24.0", titleInfo.Bounds.H)
	}
	cancelRect := requireFind(t, tt, l10n.TR("sweep.action.cancel"))
	if cancelRect.H != 28 || cancelRect.Y < 9 || headerHeight-(cancelRect.Y+cancelRect.H) < 9 {
		t.Fatalf("header toolbar button %+v invalid in %.1fpx header", cancelRect, headerHeight)
	}
	if staleRect := requireFind(t, tt, l10n.TR("sweep.result.stale")); staleRect.Y < headerHeight {
		t.Fatalf("sweep stale badge %+v remained inside header [0, %.1f]", staleRect, headerHeight)
	}
}
