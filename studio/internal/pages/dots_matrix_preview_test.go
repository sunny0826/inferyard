//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/l10n"
)

func TestDesignSystemDotsEngineShowcaseRendersAndMorphs(t *testing.T) {
	p := newPreviewSession(context.Background())
	p.openDesignSystemScene()

	dark := false
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(studioThemeFor(c, dark))
		ui.Column(c).Fill().Padding(16).Background(tokens(c).Color.Canvas).Children(func() {
			p.dsDotsEngineCard(c)
		})
	}, 1160, 440)
	tt.Frame()
	tt.Advance(240 * time.Millisecond)

	// Switch to dark theme and verify state morphing Working -> Done -> Failed + progress step.
	dark = true
	tt.Frame()
	if err := tt.Click(l10n.TR("preview.ds.dots.state_done")); err != nil {
		t.Fatalf("click done state: %v", err)
	}
	tt.Advance(950 * time.Millisecond)
	if err := tt.Click(l10n.TR("preview.ds.dots.state_failed")); err != nil {
		t.Fatalf("click failed state: %v", err)
	}
	tt.Advance(950 * time.Millisecond)
	if err := tt.Click(l10n.TR("preview.ds.dots.step_progress")); err != nil {
		t.Fatalf("click step progress: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
}
