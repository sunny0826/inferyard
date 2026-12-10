package pages

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func newModelCardsTestState(t *testing.T, extraRoots []string) (*viewState, *ui.Tester) {
	t.Helper()
	svc, _ := newTestService(t, core.UserSettings{
		ExtraModelsRoots: extraRoots,
	}, nil)
	settings := svc.Settings()
	modelsRoot := emptyText(settings.Effective.ModelsRoot)
	s := readyState("models")
	s.ctx = t.Context()
	s.service = svc
	s.settingsLoaded = true
	s.downloadSource = core.DownloadSourceModelScope
	s.settings = settings
	s.loadSettings(settings)
	qwen4bDir := filepath.Join(modelsRoot, "qwen3-4b-q4km")
	modelRoots := append([]string{modelsRoot}, extraRoots...)
	s.registry = core.Registry{
		Models: []core.ModelAsset{
			{Name: "Qwen3-4B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen3", ContextLength: ptr(int64(40960)), SizeBytes: ptr(int64(2497280256)), Available: true, Path: filepath.Join(qwen4bDir, "Qwen3-4B-Q4_K_M.gguf"), Deletable: true},
			{Name: "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Format: "gguf", Architecture: "bonsai", ContextLength: ptr(int64(32768)), SizeBytes: ptr(int64(5993834848)), Available: true, Path: filepath.Join(modelsRoot, "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf"), Deletable: true},
			{Name: "Qwen3-0.6B-4bit", Format: "directory", Architecture: "qwen3", ContextLength: ptr(int64(40960)), SizeBytes: ptr(int64(420000000)), Available: true, Path: filepath.Join(modelsRoot, "Qwen3-0.6B-4bit"), Deletable: true},
			{Name: "Custom-Local-Llama-8B-Q5_K_M.gguf", Format: "gguf", Architecture: "llama", ContextLength: ptr(int64(8192)), SizeBytes: ptr(int64(6150000000)), Available: true, Path: filepath.Join(modelsRoot, "Custom-Local-Llama-8B-Q5_K_M.gguf"), Deletable: true},
			{Name: "Qwen3-0.6B-Q8_0.gguf", Format: "gguf", Architecture: "qwen3", ContextLength: ptr(int64(40960)), SizeBytes: ptr(int64(639446688)), Available: true, Path: filepath.Join(modelsRoot, "Qwen3-0.6B-Q8_0.gguf"), Deletable: true},
			{Name: "DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen2", ContextLength: ptr(int64(32768)), SizeBytes: ptr(int64(19 << 30)), Available: false, Reason: "path_missing", Path: "/Volumes/ExternalSSD/models/DeepSeek-R1-Distill-32B-Q4_K_M.gguf"},
		},
		Engines:         []core.EngineAsset{{Name: "llama-cpp · llama-server", Family: "llama-cpp", Path: filepath.Join(modelsRoot, "..", "engines", "llama-server"), Deletable: true}},
		DefaultEngine:   "llama-cpp · llama-server",
		TotalModelBytes: 2497280256 + 5993834848 + 420000000 + 6150000000 + 639446688 + (19 << 30),
		DiskFreeBytes:   ptr(int64(160 << 30)),
		ModelRoots:      modelRoots,
	}
	s.checks = eligibleChecks(s.registry.Engines...)
	s.model = "Qwen3-4B-Q4_K_M.gguf"
	s.modelEvidence = map[string]core.ModelEvidenceSummary{
		core.NormalizeModelEvidenceKey("Qwen3-4B-Q4_K_M.gguf"): {
			Best:     &core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 68.4, ReportRef: "rep-1"},
			ByEngine: []core.EngineSpeedRecord{{Engine: "llama-cpp", TokensPerSecond: 68.4, ReportRef: "rep-1"}, {Engine: "omlx", TokensPerSecond: 61.2, ReportRef: "rep-1"}},
		},
		core.NormalizeModelEvidenceKey("Ternary-Bonsai-2.5-27B-PTQ1_0.gguf"): {
			Best:     &core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 34.8, ReportRef: "rep-1"},
			ByEngine: []core.EngineSpeedRecord{{Engine: "llama-cpp", TokensPerSecond: 34.8, ReportRef: "rep-1"}},
		},
	}
	s.device.Snapshot = json.RawMessage(`{"cpu_model":"Apple M3 Max","logical_cpus":16,"memory_total_bytes":51539607552,"apple_silicon":true}`)
	qwenEntry, _ := core.CatalogEntryByID("model-qwen3-4b-q4km")
	smolEntry, _ := core.CatalogEntryByID("model-smollm2-135m")
	s.downloads = []core.DownloadTask{
		{TaskId: "dl-qwen4b-done", Kind: "model", State: "done", SourceUrl: qwenEntry.MirrorURL, OutName: "qwen3-4b-q4km", OutDir: qwen4bDir, FileName: ptr("Qwen3-4B-Q4_K_M.gguf"), DownloadedBytes: qwenEntry.Bytes, TotalBytes: ptr(qwenEntry.Bytes)},
		{TaskId: "dl-smollm2-active", Kind: "model", State: "downloading", SourceUrl: smolEntry.MirrorURL, OutName: "smollm2-135m", OutDir: filepath.Join(modelsRoot, "smollm2-135m"), FileName: ptr("SmolLM2-135M-Instruct-Q4_K_M.gguf"), DownloadedBytes: smolEntry.Bytes / 2, TotalBytes: ptr(smolEntry.Bytes), BytesPerSecond: ptr(float64(18 << 20))},
	}
	tt := renderThemed(s.view, 1280, 2400)
	tt.Frame()
	return s, tt
}

func TestModelCardsRenderMetadataAndHomepageActions(t *testing.T) {
	s, tt := newModelCardsTestState(t, nil)
	click(t, tt, l10n.TR("models.tab.installed"))
	tt.Frame()
	requireTexts(t, tt, "Qwen3-4B-Q4_K_M.gguf", "40K", "27B", "PTQ1_0")

	topRightOpenDir := l10n.TRf("models.action.open_dir_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	requireNoRole(t, tt, ui.RoleButton, topRightOpenDir)

	dirTrigger := l10n.TRf("models.card.dir_popover_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	requireRole(t, tt, ui.RoleButton, dirTrigger)
	click(t, tt, dirTrigger)
	tt.Frame()
	if !tt.HasText(s.registry.Models[0].Path) {
		t.Fatalf("expected popover to display absolute path %q, texts=%v", s.registry.Models[0].Path, tt.Texts())
	}

	copyLabel := l10n.TRf("models.card.copy_path_label", "name", "Qwen3-4B-Q4_K_M.gguf")
	requireRole(t, tt, ui.RoleButton, copyLabel)
	requireRole(t, tt, ui.RoleButton, topRightOpenDir)
	click(t, tt, copyLabel)
	tt.Frame()
	if got := tt.Clipboard(); got != s.registry.Models[0].Path {
		t.Fatalf("Clipboard() = %q, want %q", got, s.registry.Models[0].Path)
	}
	requireTexts(t, tt, l10n.TRf("downloads.toast.copied", "label", l10n.TR("models.card.path_title")))
	click(t, tt, dirTrigger)
	tt.Frame()

	hfNode := requireRole(t, tt, ui.RoleButton, l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", "Qwen3-4B-Q4_K_M.gguf"))
	msNode := requireRole(t, tt, ui.RoleButton, l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", "Qwen3-4B-Q4_K_M.gguf"))
	if hfNode.Bounds.W > 36 || msNode.Bounds.W > 36 {
		t.Fatalf("expected compact icon homepage buttons (<=36px), got HF=%.1f MS=%.1f", hfNode.Bounds.W, msNode.Bounds.W)
	}

	qwenEntry, ok := core.CatalogEntryByID("model-qwen3-4b-q4km")
	if !ok {
		t.Fatal("expected qwen3-4b catalog entry")
	}
	for _, label := range []string{
		l10n.TRf("models.card.homepage_label", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
		l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
		l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", "Custom-Local-Llama-8B-Q5_K_M.gguf"),
	} {
		requireNoRole(t, tt, ui.RoleButton, label)
	}

	click(t, tt, l10n.TR("models.tab.downloadable"))
	s.modelLibrary.catalogQuery = "Qwen3-4B"
	tt.Frame()
	catalogHF := l10n.TRf("models.card.homepage_source_label", "source", "Hugging Face", "name", modelCatalogTitle(qwenEntry))
	catalogMS := l10n.TRf("models.card.homepage_source_label", "source", "ModelScope", "name", modelCatalogTitle(qwenEntry))
	requireRole(t, tt, ui.RoleButton, catalogHF)
	requireRole(t, tt, ui.RoleButton, catalogMS)
	wantToast := l10n.TRf("downloads.toast.opened_url", "label", modelCatalogTitle(qwenEntry))
	for _, btn := range []string{catalogHF, catalogMS} {
		click(t, tt, btn)
		tt.Frame()
		requireTexts(t, tt, wantToast)
	}
	opened := tt.OpenedURLs()
	if !slices.Contains(opened, "https://huggingface.co/Qwen/Qwen3-4B-GGUF") ||
		!slices.Contains(opened, "https://modelscope.cn/Qwen/Qwen3-4B-GGUF") {
		t.Fatalf("expected both HF and ModelScope URLs opened, got %v", opened)
	}
}

func TestModelCardsSearchAndPagination(t *testing.T) {
	s, tt := newModelCardsTestState(t, nil)
	click(t, tt, l10n.TR("models.tab.installed"))
	tt.Frame()
	requireTexts(t, tt, "Qwen3-4B-Q4_K_M.gguf")
	requireNoTexts(t, tt, "DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
	click(t, tt, l10n.TR("models.pagination.next")+" · "+l10n.TR("models.section.installed_models"))
	tt.Frame()
	requireTexts(t, tt, "DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
	requireNoTexts(t, tt, "Custom-Local-Llama-8B-Q5_K_M.gguf")

	s.modelLibrary.installedQuery = "DeepSeek"
	tt.Frame()
	if s.modelLibrary.installedPage != 0 {
		t.Fatalf("installedPage = %d, want 0", s.modelLibrary.installedPage)
	}
	requireTexts(t, tt, "DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
	s.modelLibrary.installedQuery = "nonexistent-xyz"
	tt.Frame()
	requireTexts(t, tt, l10n.TR("models.search.no_match_title"))
}

func TestDownloadedModelCardTitleAndDropdownLabel(t *testing.T) {
	s, tt := newModelCardsTestState(t, nil)
	s.modelsTab = modelsTabInstalled
	modelsRoot := emptyText(s.settings.Effective.ModelsRoot)
	wantCardTitle := "Qwen3-0.6B-Q8_0 · Qwen3-0.6B-Q8_0.gguf"
	s.registry.Models = []core.ModelAsset{
		{Name: wantCardTitle, Format: "gguf", Architecture: "qwen3", Path: filepath.Join(modelsRoot, "Qwen3-0.6B-Q8_0", "Qwen3-0.6B-Q8_0.gguf"), Available: true, Deletable: true},
		{Name: "Qwen3.6-35B-A3B", Format: "strata_pack", Path: filepath.Join(modelsRoot, "strata-qwen.json"), Available: true},
	}
	tt.Frame()

	assertCard := func(cardTitle, formatBadge string) {
		t.Helper()
		b := requireRole(t, tt, ui.RoleGroup, cardTitle).Bounds
		hasTitle, hasFormat := false, false
		for _, node := range tt.AccessAll() {
			r := node.Bounds
			if node.Role == ui.RoleText && r.X >= b.X && r.Y >= b.Y && r.X+r.W <= b.X+b.W && r.Y+r.H <= b.Y+b.H {
				hasTitle = hasTitle || node.Name == cardTitle
				hasFormat = hasFormat || node.Name == formatBadge
			}
		}
		if !hasTitle || !hasFormat {
			t.Fatalf("card %q missing scoped texts (hasTitle=%v hasFormat=%v wantFormat=%q)", cardTitle, hasTitle, hasFormat, formatBadge)
		}
	}
	assertCard(wantCardTitle, "GGUF")
	if got := modelLabel(s.registry.Models[0]); got != wantCardTitle+" · GGUF" {
		t.Fatalf("modelLabel = %q, want %q", got, wantCardTitle+" · GGUF")
	}
	if got := l10n.T(l10n.LanguageZhHans, "core.engine_catalog.model_format.polystrata_pack"); !strings.Contains(got, "PolyStrata") || strings.Contains(got, "Strata Pack") {
		t.Fatalf("unexpected zh-Hans strata_pack label %q", got)
	}
	assertCard("Qwen3.6-35B-A3B", core.ModelFormatLabel("strata_pack"))
	if got := modelLabel(s.registry.Models[1]); got != "Qwen3.6-35B-A3B · PolyStrata" {
		t.Fatalf("strata modelLabel = %q", got)
	}
}
