package kubai

import (
	"image/color"
	"io/fs"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

var allIcons = []struct {
	name string
	file string
	fn   func() *ui.SVG
}{
		{"Activity", "activity", Activity},
		{"ArrowLeft", "arrow-left", ArrowLeft},
		{"ArrowRight", "arrow-right", ArrowRight},
		{"ArrowUp", "arrow-up", ArrowUp},
		{"ArrowUpRight", "arrow-up-right", ArrowUpRight},
		{"Bell", "bell", Bell},
		{"Box", "cube", Box},
		{"Check", "check", Check},
		{"ChevronDown", "chevron-down", ChevronDown},
		{"ChevronRight", "chevron-right", ChevronRight},
		{"ChevronUp", "chevron-up", ChevronUp},
		{"CircleAlert", "circle-alert", CircleAlert},
		{"CircleArrowUp", "circle-arrow-up", CircleArrowUp},
		{"CircleCheck", "circle-check", CircleCheck},
		{"Clock", "clock", Clock},
		{"Code", "code", Code},
		{"Copy", "copy", Copy},
		{"Cpu", "cpu", Cpu},
		{"Download", "download", Download},
		{"ExternalLink", "external-link", ExternalLink},
		{"Eye", "eye", Eye},
		{"FileSearch", "file-search", FileSearch},
		{"FileText", "file-text", FileText},
		{"Folder", "folder", Folder},
		{"FolderOpen", "folder-open", FolderOpen},
		{"FolderPlus", "folder-plus", FolderPlus},
		{"Gauge", "gauge", Gauge},
		{"Globe", "globe", Globe},
		{"HardDrive", "hard-drive", HardDrive},
		{"History", "history", History},
		{"Inbox", "inbox", Inbox},
		{"Info", "info", Info},
		{"Layers", "layers", Layers},
		{"Link", "link", Link},
		{"List", "list", List},
		{"MessageSquare", "message-square", MessageSquare},
		{"Monitor", "monitor", Monitor},
		{"Moon", "moon", Moon},
		{"Play", "play", Play},
		{"Plus", "plus", Plus},
		{"RefreshCw", "sync", RefreshCw},
		{"RotateCw", "rotate-cw", RotateCw},
		{"Search", "search", Search},
		{"Server", "server", Server},
		{"Settings", "settings", Settings},
		{"Share", "share", Share},
		{"SlidersHorizontal", "sliders", SlidersHorizontal},
		{"Square", "stop", Square},
		{"Star", "star", Star},
		{"Sun", "sun", Sun},
		{"Trash", "trash", Trash},
		{"TriangleAlert", "triangle-alert", TriangleAlert},
		{"Unlink", "unlink", Unlink},
		{"X", "x", X},
}

func TestAllIconsParseAndRender(t *testing.T) {
	getters := allIcons

	seen := make(map[string]bool, len(getters))
	for _, g := range getters {
		seen[g.file+".svg"] = true
		svg := g.fn()
		if svg == nil {
			t.Fatalf("icon %s returned nil SVG", g.name)
		}
		if svg != load(g.file) {
			t.Fatalf("icon %s did not load expected %s.svg", g.name, g.file)
		}
		if unsupported := svg.Unsupported(); len(unsupported) > 0 {
			t.Fatalf("icon %s (%s.svg) has unsupported SVG features: %v", g.name, g.file, unsupported)
		}
		if w, h := svg.Size(); w != 24 || h != 24 {
			t.Fatalf("icon %s (%s.svg) size = %.1fx%.1f, want 24x24", g.name, g.file, w, h)
		}
		img := svg.Image(24, 24, color.Black)
		nonEmpty := 0
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] > 0 {
				nonEmpty++
			}
		}
		if nonEmpty == 0 {
			t.Fatalf("icon %s (%s.svg) rendered completely empty", g.name, g.file)
		}
	}

	entries, err := fs.ReadDir(svgFS, "svg")
	if err != nil {
		t.Fatalf("read embedded svg dir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".svg") {
			continue
		}
		if !seen[name] {
			t.Fatalf("unreferenced embedded svg file: %s", name)
		}
	}
}
