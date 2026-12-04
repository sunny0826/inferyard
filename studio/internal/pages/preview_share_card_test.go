//go:build ui_debug && !release

package pages

import (
	"context"
	"os"
	"testing"

	"inferyard/studio/internal/l10n"
)

func TestPreviewShareCardSceneInteractive(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 900)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.share_card")))
	tt.Frame()

	s := p.state
	if s.shareCard == nil || !s.shareCard.open || len(s.shareCard.pngBytes) == 0 || s.shareCard.preview == nil {
		t.Fatalf("expected share_card preview scene to open dialog with rendered PNG preview")
	}

	click(t, tt, l10n.TR("share_card.template.pareto"))
	tt.Frame()
	if s.shareCard.opts.Template != shareTemplatePareto {
		t.Fatalf("expected pareto template after click, got %v", s.shareCard.opts.Template)
	}

	click(t, tt, l10n.TR("share_card.ratio.portrait"))
	tt.Frame()
	wantPortraitW := shareCardCanvasWidth(shareRatioPortrait) * int(shareCardRenderScale)
	if s.shareCard.opts.Ratio != shareRatioPortrait || s.shareCard.imgW != wantPortraitW {
		t.Fatalf("expected portrait ratio (%d px), got ratio=%v imgW=%d", wantPortraitW, s.shareCard.opts.Ratio, s.shareCard.imgW)
	}

	click(t, tt, l10n.TR("share_card.dialog.copy"))
	tt.Frame()
	click(t, tt, l10n.TR("share_card.dialog.save"))
	tt.Frame()
	if len(s.pendingToasts) == 0 && s.activeToastID == "" {
		t.Fatalf("expected preview copy/save actions to trigger status toast feedback")
	}

	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("read isolated preview home: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("share_card preview scene must not write files to disk, found %d entries", len(entries))
	}
}
