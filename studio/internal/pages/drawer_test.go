package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
)

func TestDrawerTitleHasNoHeaderHeightTopGap(t *testing.T) {
	open := true
	const title = "Drawer Header Alignment"
	var headerHeight float32
	var cardPad float32

	tt := ui.NewTester(func(c *ui.Context) {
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
	// Title sits inside a 28px header row centered vertically with 1px border + cardPad top padding.
	maxExpectedY := cardPad + 16
	if rect.Y > maxExpectedY {
		t.Fatalf("drawer title Y = %.1f, expected <= %.1f", rect.Y, maxExpectedY)
	}
}

func TestContentViewTitleAlignsDirectlyBelowHeader(t *testing.T) {
	s := readyState("services")
	var headerHeight float32
	var pagePad float32

	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		headerHeight = sidebar.HeaderHeight(c)
		pagePad = tokens(c).Density.Page
		s.contentView(c)
	}, 1120, 800)

	rect, ok := tt.Find("服务")
	if !ok {
		t.Fatal("services page title not found")
	}
	if rect.Y < headerHeight {
		t.Fatalf("page title Y = %.1f, expected >= header height %.1f so top controls stay clickable", rect.Y, headerHeight)
	}
	if rect.Y >= headerHeight+pagePad {
		t.Fatalf("page title Y = %.1f, expected < %.1f (no extra Density.Page top gap below header)", rect.Y, headerHeight+pagePad)
	}
}
