package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultOutPath  = "build/design-tokens.css"
	defaultDemoPath = "build/design-tokens-demo.html"
	defaultFontsDir = "internal/pages/fonts"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("design-tokens", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("out", "", "CSS output path ('-' for stdout; defaults to build/design-tokens.css when neither --out nor --demo is set)")
	demoPath := fs.String("demo", "", "optional standalone HTML showcase output path (defaults to build/design-tokens-demo.html when neither --out nor --demo is set)")
	fontsDir := fs.String("fonts-dir", defaultFontsDir, "directory containing Geist-*.ttf (empty omits @font-face rules)")
	embedFonts := fs.Bool("embed-fonts", false, "embed Geist TTF fonts as base64 data URIs for portable single-file HTML")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	resolvedOut, resolvedDemo := *outPath, *demoPath
	if resolvedOut == "" && resolvedDemo == "" {
		resolvedOut = defaultOutPath
		resolvedDemo = defaultDemoPath
	}

	if err := exportCSSOutput(resolvedOut, *fontsDir, *embedFonts, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if err := exportDemoOutput(resolvedDemo, *fontsDir, *embedFonts, stderr); err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	return 0
}

func exportCSSOutput(outPath, fontsDir string, embedFonts bool, stdout, statusOut io.Writer) error {
	if outPath == "" {
		return nil
	}
	css, err := GenerateCSS(cssOptionsForTarget(outPath, fontsDir, embedFonts))
	if err != nil {
		return fmt.Errorf("export design tokens css: %w", err)
	}
	if outPath == "-" {
		if _, err := io.WriteString(stdout, css); err != nil {
			return fmt.Errorf("write stdout: %w", err)
		}
		return nil
	}
	if err := writeTextFile(outPath, css); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	fmt.Fprintf(statusOut, "Wrote CSS tokens: %s\n", outPath)
	return nil
}

func exportDemoOutput(demoPath, fontsDir string, embedFonts bool, statusOut io.Writer) error {
	if demoPath == "" {
		return nil
	}
	demoCSS, err := GenerateCSS(cssOptionsForTarget(demoPath, fontsDir, embedFonts))
	if err != nil {
		return fmt.Errorf("export demo css: %w", err)
	}
	if err := writeTextFile(demoPath, GenerateDemoHTML(demoCSS)); err != nil {
		return fmt.Errorf("write %s: %w", demoPath, err)
	}
	fmt.Fprintf(statusOut, "Wrote HTML demo:  %s\n", demoPath)
	return nil
}

func cssOptionsForTarget(targetPath, fontsDir string, embedFonts bool) CSSOptions {
	trimmedFonts := strings.TrimSpace(fontsDir)
	if trimmedFonts == "" {
		return CSSOptions{}
	}
	if embedFonts {
		return CSSOptions{FontsDir: trimmedFonts, EmbedFonts: true}
	}
	return CSSOptions{FontsDir: trimmedFonts, FontURLRel: relativeFontURL(targetPath, trimmedFonts)}
}

func relativeFontURL(targetPath, fontsDir string) string {
	absFonts, err := filepath.Abs(fontsDir)
	if err != nil {
		return filepath.ToSlash(fontsDir)
	}
	if targetPath == "-" {
		return "file://" + filepath.ToSlash(absFonts)
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "file://" + filepath.ToSlash(absFonts)
	}
	rel, err := filepath.Rel(filepath.Dir(absTarget), absFonts)
	if err != nil {
		return "file://" + filepath.ToSlash(absFonts)
	}
	return filepath.ToSlash(rel)
}

func writeTextFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
