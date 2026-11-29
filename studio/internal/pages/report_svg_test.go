package pages

import (
	"encoding/base64"
	"strings"
	"testing"

	"inferyard/studio/internal/inferyard"
)

func decodeEmbeddedSVG(t *testing.T, html string) string {
	t.Helper()
	const marker = `src="data:image/svg+xml;base64,`
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatalf("missing svg data URI in %s", html)
	}
	rest := html[start+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		t.Fatalf("unterminated data URI in %s", html)
	}
	raw, err := base64.StdEncoding.DecodeString(rest[:end])
	if err != nil {
		t.Fatalf("decode embedded base64: %v", err)
	}
	return string(raw)
}

func TestBuildSVGPreviewHTMLSandboxNamespaceAndSizeLimit(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><circle r="6"><animate attributeName="r" values="6;9;6" dur="1s" repeatCount="indefinite"/></circle></svg>`
	html, ok := buildSVGPreviewHTML(svg)
	if !ok {
		t.Fatal("expected valid SVG preview HTML")
	}
	if !strings.Contains(html, "default-src 'none'; img-src data:; style-src 'unsafe-inline';") {
		t.Fatalf("missing strict CSP header: %s", html)
	}
	if got := decodeEmbeddedSVG(t, html); got != svg {
		t.Fatalf("expected existing xmlns SVG preserved verbatim, got %q", got)
	}
	if strings.Contains(html, "<svg") || strings.Contains(html, "<script>") {
		t.Fatalf("raw SVG markup must never be embedded directly in HTML: %s", html)
	}

	// Table-driven namespace normalization covering all four root namespace cases plus BOM/prolog/charset fallback.
	cases := []struct {
		name   string
		input  string
		wantOK bool
		want   string
	}{
		{
			name:   "existing default SVG namespace preserved",
			input:  `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`,
			wantOK: true,
			want:   `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`,
		},
		{
			name:   "prefixed SVG namespace preserved",
			input:  `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:circle r="4"/></svg:svg>`,
			wantOK: true,
			want:   `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:circle r="4"/></svg:svg>`,
		},
		{
			name:   "bare svg injects default namespace",
			input:  `<svg viewBox="0 0 64 64"><circle r="6"><animate attributeName="r" values="6;9;6" dur="1s"/></circle></svg>`,
			wantOK: true,
			want:   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle r="6"><animate attributeName="r" values="6;9;6" dur="1s"/></circle></svg>`,
		},
		{
			name:   "empty double-quoted xmlns replaced in place",
			input:  `<svg xmlns="" viewBox="0 0 64 64"><circle r="4"/></svg>`,
			wantOK: true,
			want:   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle r="4"/></svg>`,
		},
		{
			name:   "empty single-quoted xmlns replaced while preserving xmlns:xlink",
			input:  `<svg xmlns:xlink="http://www.w3.org/1999/xlink" xmlns=''><circle r="4"/></svg>`,
			wantOK: true,
			want:   `<svg xmlns:xlink="http://www.w3.org/1999/xlink" xmlns='http://www.w3.org/2000/svg'><circle r="4"/></svg>`,
		},
		{
			name:   "xmlns inside another attribute value is never corrupted",
			input:  `<svg aria-label="sample xmlns=''"><circle r="6"/></svg>`,
			wantOK: true,
			want:   `<svg xmlns="http://www.w3.org/2000/svg" aria-label="sample xmlns=''"><circle r="6"/></svg>`,
		},
		{
			name:   "utf8 BOM bare svg injects namespace after BOM",
			input:  "\ufeff<svg><circle r=\"4\"/></svg>",
			wantOK: true,
			want:   "\ufeff<svg xmlns=\"http://www.w3.org/2000/svg\"><circle r=\"4\"/></svg>",
		},
		{
			name:   "xml decl and comment prolog injects namespace on root svg",
			input:  "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- pelican -->\n<svg xmlns:xlink=\"http://www.w3.org/1999/xlink\"><circle r=\"4\"/></svg>",
			wantOK: true,
			want:   "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- pelican -->\n<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><circle r=\"4\"/></svg>",
		},
		{
			name:   "non-SVG namespace rejected without rewriting",
			input:  `<svg xmlns="http://example.com"><circle r="4"/></svg>`,
			wantOK: false,
		},
		{
			name:   "ISO-8859-1 bare svg still gets SVG namespace",
			input:  `<?xml version="1.0" encoding="ISO-8859-1"?><svg><circle r="4"/></svg>`,
			wantOK: true,
			want:   `<?xml version="1.0" encoding="ISO-8859-1"?><svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`,
		},
		{
			name:   "US-ASCII bare svg still gets SVG namespace",
			input:  `<?xml version="1.0" encoding="US-ASCII"?><svg><circle r="4"/></svg>`,
			wantOK: true,
			want:   `<?xml version="1.0" encoding="US-ASCII"?><svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := buildSVGPreviewHTML(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("buildSVGPreviewHTML ok=%v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if got := decodeEmbeddedSVG(t, doc); got != tc.want {
				t.Fatalf("embedded svg = %q, want %q", got, tc.want)
			}
		})
	}

	if _, ok := buildSVGPreviewHTML(""); ok {
		t.Fatal("empty SVG must be rejected")
	}
	oversized := strings.Repeat("a", inferyard.StudioMaxSVGBytes+1)
	if _, ok := buildSVGPreviewHTML(oversized); ok {
		t.Fatal("oversized SVG must be rejected")
	}
}
