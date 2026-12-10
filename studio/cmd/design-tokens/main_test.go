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
		if !strings.Contains(css, want) {
			t.Fatalf("missing font-face URL %s", want)
		}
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
			assertContains(t, block, "--btn-solid-danger-bg: ")
			assertContains(t, block, "--btn-quiet-danger-bg: ")
			assertContains(t, block, "--btn-danger-bg: ")
		}
	}

	// All 5 font-size presets match design.ResolveTokens base font sizes.
	for _, fs := range design.AllFontSizeSpecs() {
		tok, _ := resolveTokens(design.AccentCobalt, false, fs.ID)
		sel := `:root[data-font-size="` + fs.ID + `"]`
		block := extractSelectorBlock(t, css, sel)
		assertContains(t, block, "--font-size-base: "+px(tok.Type.Body)+";")
		assertContains(t, block, "--type-header-title: "+px(tok.Type.HeaderTitle)+";")
	}

	// Tactile primary button matches studio/internal/design/button_tokens.go.
	lightPrimary := design.TactilePrimaryTokens(false)
	assertContains(t, css, "--btn-primary-bg: "+cssGradient(lightPrimary.Rest.FaceFrom, lightPrimary.Rest.FaceTo)+";")
	darkPrimary := design.TactilePrimaryTokens(true)
	assertContains(t, css, "--btn-primary-bg: "+cssGradient(darkPrimary.Rest.FaceFrom, darkPrimary.Rest.FaceTo)+";")
	assertContains(t, css, ".iy-btn-primary")
	assertContains(t, css, ".iy-btn-quiet-danger")
	assertContains(t, css, ".iy-btn-solid-danger")
}

func TestRunCLIOutputsAndEmbedFonts(t *testing.T) {
	tmp := t.TempDir()
	fontsDir := filepath.Join("..", "..", "internal", "pages", "fonts")

	// Stdout mode with --out -
	var stdout, stderr bytes.Buffer
	code := run([]string{"--out", "-", "--fonts-dir", ""}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("stdout run exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "--color-canvas:") || strings.Contains(stdout.String(), "@font-face") {
		t.Fatalf("unexpected stdout CSS output (len=%d)", stdout.Len())
	}

	// File + standalone demo with embedded Geist fonts.
	outFile := filepath.Join(tmp, "tokens.css")
	demoFile := filepath.Join(tmp, "demo.html")
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"--out", outFile, "--demo", demoFile, "--fonts-dir", fontsDir, "--embed-fonts"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("file+demo run exited %d: %s", code, stderr.String())
	}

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
	assertContains(t, string(rawHTML), "data-accent=\"cobalt\"")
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
	idx := strings.Index(css, selector)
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
