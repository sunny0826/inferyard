package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/studio/internal/design"
)

func TestGenerateCSSParityWithDesignTokens(t *testing.T) {
	css, err := GenerateCSS(CSSOptions{FontURLRel: "../internal/pages/fonts"})
	if err != nil {
		t.Fatalf("GenerateCSS failed: %v", err)
	}

	// Deterministic across repeated runs.
	css2, err := GenerateCSS(CSSOptions{FontURLRel: "../internal/pages/fonts"})
	if err != nil {
		t.Fatalf("second GenerateCSS failed: %v", err)
	}
	if css != css2 {
		t.Fatalf("GenerateCSS output is not deterministic")
	}

	// All 4 Geist @font-face declarations present.
	for _, spec := range geistFontFaces {
		want := `url("../internal/pages/fonts/` + spec.file + `")`
		assertContains(t, css, want)
	}

	// All 5 accent specs x light/dark present with exact source hex colors.
	for _, acc := range design.AllAccentSpecs() {
		for _, tc := range []struct {
			mode string
			p    design.PaletteColors
		}{
			{"light", acc.Light},
			{"dark", acc.Dark},
		} {
			sel := `:root[data-accent="` + acc.ID + `"][data-theme="` + tc.mode + `"]`
			block := extractSelectorBlock(t, css, sel)
			assertContains(t, block, "--color-canvas: "+cssColor(tc.p.Background)+";")
			assertContains(t, block, "--color-sunken: "+cssColor(tc.p.Sunken)+";")
			assertContains(t, block, "--color-surface: "+cssColor(tc.p.Surface)+";")
			assertContains(t, block, "--color-accent: "+cssColor(tc.p.Accent)+";")
			assertContains(t, block, "--color-fg-primary: "+cssColor(tc.p.Text)+";")
			assertContains(t, block, "--btn-solid-danger-from: ")
			assertContains(t, block, "--btn-quiet-danger-from: ")
			assertContains(t, block, "--btn-danger-from: ")
		}
	}

	// All 5 font-size presets export exact base font size, button u factors, and link arrow metrics.
	for _, fs := range design.AllFontSizeSpecs() {
		tok, metrics := resolveTokens(design.AccentCobalt, false, fs.ID)
		sel := `:root[data-font-size="` + fs.ID + `"]`
		block := extractSelectorBlock(t, css, sel)
		assertContains(t, block, "--font-size-base: "+px(tok.Type.Body)+";")
		assertContains(t, block, "--type-header-title: "+px(tok.Type.HeaderTitle)+";")
		assertContains(t, block, "--btn-sm-u: "+fmtNum(float64(metrics[0].U), 4)+";")
		assertContains(t, block, "--btn-md-u: "+fmtNum(float64(metrics[1].U), 4)+";")
		assertContains(t, block, "--btn-lg-u: "+fmtNum(float64(metrics[2].U), 4)+";")
		assertContains(t, block, "--btn-md-arrow-size: "+px(metrics[1].ArrowSize)+";")
		assertContains(t, block, "--btn-md-arrow-nudge-x: "+px(metrics[1].ArrowNudgeX)+";")
	}

	// Tactile button shadows referencing var(--btn-u) MUST live on .iy-btn scope (never :root)
	// so CSS evaluates calc(... * var(--btn-u)) against each button's own SM/MD/LG --btn-u value.
	lightPrimary := design.TactilePrimaryTokens(false)
	assertContains(t, css, "@property --iy-btn-from")
	assertContains(t, css, "@property --iy-btn-to")
	assertContains(t, css, "--btn-primary-from: "+cssColor(lightPrimary.Rest.FaceFrom)+";")
	assertContains(t, css, "--btn-primary-to: "+cssColor(lightPrimary.Rest.FaceTo)+";")
	assertContains(t, css, "--btn-primary-active-from: "+cssColor(lightPrimary.Pressed.FaceFrom)+";")
	lightShadowBlock := extractSelectorBlock(t, css, `:root .iy-btn, :root[data-theme="light"] .iy-btn`)
	assertContains(t, lightShadowBlock, "--btn-primary-shadow: "+cssButtonShadows(lightPrimary.Rest)+";")
	assertContains(t, lightShadowBlock, "--btn-primary-active-shadow: "+cssButtonShadows(lightPrimary.Pressed)+";")
	darkShadowBlock := extractSelectorBlock(t, css, `:root[data-theme="dark"] .iy-btn`)
	assertContains(t, darkShadowBlock, "--btn-primary-shadow: "+cssButtonShadows(design.TactilePrimaryTokens(true).Rest)+";")
	assertNoRootBtnUReference(t, css)
	assertContains(t, cssButtonShadows(lightPrimary.Rest), "calc(1px * var(--btn-u))")
	assertContains(t, cssButtonShadows(lightPrimary.Pressed), "inset 0 0 0 0 transparent")
	assertContains(t, cssButtonShadows(lightPrimary.Pressed), ", 0 0 0 0 transparent")

	darkPrimary := design.TactilePrimaryTokens(true)
	assertContains(t, css, "--btn-primary-from: "+cssColor(darkPrimary.Rest.FaceFrom)+";")

	// Link button renders decorative arrow with hover/active nudge.
	assertContains(t, css, ".iy-btn-link::after")
	assertContains(t, css, "translateX(var(--btn-arrow-nudge-x))")
	assertContains(t, css, ".iy-btn-quiet-danger")
	assertContains(t, css, ".iy-btn-solid-danger")
}

func TestFontURLPathEscaping(t *testing.T) {
	css, err := GenerateCSS(CSSOptions{FontURLRel: "../fonts#1/my fonts"})
	if err != nil {
		t.Fatalf("GenerateCSS with special chars failed: %v", err)
	}
	assertContains(t, css, `url("../fonts%231/my%20fonts/Geist-Regular.ttf")`)
	if strings.Contains(css, "fonts#1") {
		t.Fatalf("unescaped '#' leaked into font URL")
	}
}

func TestRunCLIOutputsAndEmbedFonts(t *testing.T) {
	tmp := t.TempDir()
	fontsDir := filepath.Join("..", "..", "internal", "pages", "fonts")

	// Pure stdout mode with --out -.
	var stdoutOnly, stderrOnly bytes.Buffer
	if code := run([]string{"--out", "-", "--fonts-dir", ""}, &stdoutOnly, &stderrOnly); code != 0 {
		t.Fatalf("stdout run exited %d: %s", code, stderrOnly.String())
	}
	if !strings.Contains(stdoutOnly.String(), "--color-canvas:") || strings.Contains(stdoutOnly.String(), "@font-face") {
		t.Fatalf("unexpected stdout CSS output (len=%d)", stdoutOnly.Len())
	}

	// Mixed --out - and --demo must keep stdout byte-for-byte identical to pure CSS.
	mixedDemo := filepath.Join(tmp, "mixed.html")
	var stdoutMixed, stderrMixed bytes.Buffer
	if code := run([]string{"--out", "-", "--demo", mixedDemo, "--fonts-dir", ""}, &stdoutMixed, &stderrMixed); code != 0 {
		t.Fatalf("mixed stdout+demo run exited %d: %s", code, stderrMixed.String())
	}
	if stdoutMixed.String() != stdoutOnly.String() {
		t.Fatalf("mixed --out - --demo polluted stdout (got %d bytes, want %d bytes)", stdoutMixed.Len(), stdoutOnly.Len())
	}
	assertContains(t, stderrMixed.String(), "Wrote HTML demo:")

	// File + standalone demo with embedded Geist fonts.
	outFile := filepath.Join(tmp, "tokens.css")
	demoFile := filepath.Join(tmp, "demo.html")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--out", outFile, "--demo", demoFile, "--fonts-dir", fontsDir, "--embed-fonts"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("file+demo run exited %d: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("file-only run unexpectedly wrote to stdout: %q", stdout.String())
	}
	assertContains(t, stderr.String(), "Wrote CSS tokens:")
	assertContains(t, stderr.String(), "Wrote HTML demo:")

	rawCSS, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read %s: %v", outFile, err)
	}
	assertContains(t, string(rawCSS), "data:font/ttf;base64,")

	rawHTML, err := os.ReadFile(demoFile)
	if err != nil {
		t.Fatalf("read %s: %v", demoFile, err)
	}
	assertContains(t, string(rawHTML), "<!doctype html>")
	assertContains(t, string(rawHTML), `data-accent="cobalt"`)
	assertContains(t, string(rawHTML), "iy-btn-quiet-danger")

	// Reject unknown flags with exit code 2.
	stdout.Reset()
	stderr.Reset()
	if badCode := run([]string{"--unknown-flag"}, &stdout, &stderr); badCode != 2 {
		t.Fatalf("unknown flag exited %d, want 2", badCode)
	}
}

func extractSelectorBlock(t *testing.T, css, selector string) string {
	t.Helper()
	idx := strings.Index(css, selector+" {")
	if idx < 0 {
		idx = strings.Index(css, selector)
	}
	if idx < 0 {
		t.Fatalf("selector %q not found in generated CSS", selector)
	}
	openBrace := strings.IndexByte(css[idx:], '{')
	closeBrace := strings.IndexByte(css[idx:], '}')
	if openBrace < 0 || closeBrace < 0 || closeBrace <= openBrace {
		t.Fatalf("malformed CSS block for selector %q", selector)
	}
	return css[idx+openBrace : idx+closeBrace+1]
}

func assertContains(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Fatalf("expected output to contain %q", needle)
	}
}

func assertNoRootBtnUReference(t *testing.T, css string) {
	t.Helper()
	rest := css
	for {
		openIdx := strings.IndexByte(rest, '{')
		if openIdx < 0 {
			return
		}
		closeIdx := strings.IndexByte(rest[openIdx:], '}')
		if closeIdx < 0 {
			return
		}
		header := strings.TrimSpace(rest[:openIdx])
		body := rest[openIdx+1 : openIdx+closeIdx]
		rest = rest[openIdx+closeIdx+1:]
		if !strings.Contains(body, "var(--btn-u)") {
			continue
		}
		// Strip leading comment blocks if present.
		if endComment := strings.LastIndex(header, "*/"); endComment >= 0 {
			header = strings.TrimSpace(header[endComment+2:])
		}
		for _, sel := range strings.Split(header, ",") {
			sel = strings.TrimSpace(sel)
			if !strings.HasSuffix(sel, ".iy-btn") {
				t.Fatalf("selector %q references var(--btn-u) outside .iy-btn scope", sel)
			}
		}
	}
}
