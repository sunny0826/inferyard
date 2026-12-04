package pages

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	shareCardRenderScale  float32 = 2
	shareCardProbeHeight  int     = 2400
	shareCardMinHeight    int     = 240
	shareCardMaxHeight    int     = 3600
	shareCardDefaultRatio         = shareRatioLandscape
)

// shareCardSink decouples clipboard and native save-file IO from the dialog
// state machine so unit tests and --debug-ui preview run with zero OS side effects.
type shareCardSink interface {
	CopyPNG(pngBytes []byte) error
	SavePNG(win *mygo.Window, title, defaultName string, pngBytes []byte) (savedPath string, cancelled bool, err error)
}

type osShareCardSink struct{}

func (osShareCardSink) CopyPNG(pngBytes []byte) error {
	if len(pngBytes) == 0 {
		return errors.New("empty image")
	}
	return mygo.Clipboard.WriteImage(pngBytes)
}

func (osShareCardSink) SavePNG(win *mygo.Window, title, defaultName string, pngBytes []byte) (string, bool, error) {
	if len(pngBytes) == 0 {
		return "", false, errors.New("empty image")
	}
	dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      win,
		Title:       title,
		DefaultPath: defaultName,
		Filters: []mygo.FileFilter{
			{Name: "PNG", Extensions: []string{"png"}},
		},
	})
	if err != nil {
		return "", false, err
	}
	if dest == "" {
		return "", true, nil
	}
	if filepath.Ext(dest) == "" {
		dest += ".png"
	}
	if err := writeFileAtomic(dest, pngBytes, 0o644); err != nil {
		return "", false, err
	}
	return dest, false, nil
}

func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".inferyard-card-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// renderShareCardPNG rasterizes spec offscreen into a crisp 2x Retina PNG using
// two-pass layout measurement so variable-height cards never clip or waste space.
func renderShareCardPNG(spec shareCardSpec, opts shareCardOptions) ([]byte, *image.RGBA, error) {
	if len(spec.Entries) == 0 {
		return nil, nil, errors.New("share card has no entries")
	}
	width := shareCardCanvasWidth(opts.Ratio)
	dark := resolveShareCardDark(opts.ThemeMode, opts.StudioDark)

	var measuredH float32
	view := func(c *ui.Context) {
		renderShareCardView(c, spec, opts, func(h float32) {
			if h > measuredH {
				measuredH = h
			}
		})
	}
	tt := ui.NewTesterWith(view, width, shareCardProbeHeight, ui.TesterOptions{
		Dark:        dark,
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	finalH := int(math.Ceil(float64(measuredH)))
	if finalH < shareCardMinHeight {
		finalH = shareCardMinHeight
	}
	if finalH > shareCardMaxHeight {
		finalH = shareCardMaxHeight
	}
	tt.SetSize(width, finalH)
	tt.SetScale(shareCardRenderScale)
	img := tt.Image()
	if img == nil || img.Bounds().Empty() {
		return nil, nil, errors.New("offscreen render produced empty image")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), img, nil
}
