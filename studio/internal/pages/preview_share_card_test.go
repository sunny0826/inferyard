//go:build ui_debug && !release

package pages

import (
	"testing"

	"inferyard/studio/internal/l10n"
)

func TestPreviewShareCardSceneInteractive(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1280, 900)
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.share_card")))
	tt.Frame()

	s := p.state
	if s.shareCard == nil || !s.shareCard.open || len(s.shareCard.pngBytes) == 0 || s.shareCard.preview == nil {
		t.Fatalf("expected share_card preview scene open with rendered PNG")
	}
	click(t, tt, l10n.TR("share_card.template.pareto"))
	tt.Frame()
	if s.shareCard.opts.Template != shareTemplatePareto {
		t.Fatalf("expected pareto template, got %v", s.shareCard.opts.Template)
	}
	click(t, tt, l10n.TR("share_card.ratio.portrait"))
	tt.Frame()
	wantW := shareCardCanvasWidth(shareRatioPortrait) * int(shareCardRenderScale)
	if s.shareCard.opts.Ratio != shareRatioPortrait || s.shareCard.imgW != wantW {
		t.Fatalf("expected portrait (%d px), got ratio=%v imgW=%d", wantW, s.shareCard.opts.Ratio, s.shareCard.imgW)
	}
	click(t, tt, l10n.TR("share_card.dialog.copy"))
	tt.Frame()
	click(t, tt, l10n.TR("share_card.dialog.save"))
	tt.Frame()
	if len(s.pendingToasts) == 0 && s.activeToastID == "" {
		t.Fatalf("expected copy/save toast feedback")
	}
	assertPreviewHomeClean(t, home)
}
