package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestModelsPageDefaultsToRecommendedAndSwitchesTabs(t *testing.T) {
	s, tt := newModelCardsTestState(t, nil)
	s.device.Snapshot = json.RawMessage(`{"platform":"Darwin","architecture":"arm64","apple_silicon":true,"memory_total_bytes":68719476736,"models_disk_free_bytes":549755813888,"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}}`)
	tt.Frame()
	if s.modelsTab != modelsTabRecommended {
		t.Fatalf("default modelsTab = %d, want %d", s.modelsTab, modelsTabRecommended)
	}
	if got := l10n.T(l10n.LanguageZhHans, "models.tab.recommended"); got != "推荐" {
		t.Fatalf("zh-Hans models.tab.recommended = %q, want 推荐", got)
	}
	recTab := l10n.TR("models.tab.recommended")
	instTab := l10n.TR("models.tab.installed")
	dlTab := l10n.TR("models.tab.downloadable")
	for _, lbl := range []string{recTab, instTab, dlTab} {
		requireRole(t, tt, ui.RoleTab, lbl)
	}
	requireTexts(t, tt, l10n.TR("models.catalog.spot.primary_badge"), l10n.TR("models.recommended.more_heading"))
	requireNoTexts(t, tt,
		l10n.TRf("models.catalog.spot.heading", "target", l10n.TR("models.catalog.local_target")),
		l10n.TR("models.section.installed_models"),
		l10n.TR("models.catalog.only_compatible"),
	)

	// Verify spotlight primary card aligns top & bottom with the side-picks column and contains no middle dot.
	snap := s.modelCatalogSnapshotFor("local", s.device.Snapshot)
	if snap.Spotlight.Primary == nil || len(snap.Spotlight.SidePicks) == 0 {
		t.Fatalf("expected populated spotlight for M3 Max, got %+v", snap.Spotlight)
	}
	primaryFam, ok := findCatalogFamily(snap.Families, snap.Spotlight.Primary.FamilyID)
	if !ok {
		t.Fatalf("missing primary family %q", snap.Spotlight.Primary.FamilyID)
	}
	firstPick := snap.Spotlight.SidePicks[0]
	lastPick := snap.Spotlight.SidePicks[len(snap.Spotlight.SidePicks)-1]
	firstFam, _ := findCatalogFamily(snap.Families, firstPick.FamilyID)
	lastFam, _ := findCatalogFamily(snap.Families, lastPick.FamilyID)
	primaryRect := requireRole(t, tt, ui.RoleGroup, primaryFam.Title).Bounds
	firstRect := requireRole(t, tt, ui.RoleButton, l10n.TR("models.catalog.spot."+firstPick.Role)+" "+firstFam.Title).Bounds
	lastRect := requireRole(t, tt, ui.RoleButton, l10n.TR("models.catalog.spot."+lastPick.Role)+" "+lastFam.Title).Bounds
	if !almostEq(primaryRect.Y, firstRect.Y, 1.0) || !almostEq(primaryRect.Y+primaryRect.H, lastRect.Y+lastRect.H, 1.0) {
		t.Fatalf("spotlight cards not aligned: primary=%+v firstSide=%+v lastSide=%+v", primaryRect, firstRect, lastRect)
	}
	assertNoMiddleDot := func(scope string, pageTT *ui.Tester) {
		t.Helper()
		for _, node := range pageTT.AccessAll() {
			if node.Role == ui.RoleText && strings.Contains(node.Name, "·") {
				t.Fatalf("unexpected middle dot U+00B7 in %s visible text: %q", scope, node.Name)
			}
		}
	}
	ttModelsPage := testUI(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		s.modelsPageView(c)
	}, 1120, 1800)
	assertNoMiddleDot("local modelsPageView (Recommended + active download)", ttModelsPage)

	click(t, tt, instTab)
	tt.Frame()
	if s.modelsTab != modelsTabInstalled {
		t.Fatalf("after clicking installed tab: modelsTab = %d, want %d", s.modelsTab, modelsTabInstalled)
	}
	requireTexts(t, tt, l10n.TR("models.section.installed_models"), "Qwen3-4B-Q4_K_M.gguf")
	requireNoTexts(t, tt, l10n.TR("models.catalog.spot.primary_badge"))

	click(t, tt, dlTab)
	tt.Frame()
	if s.modelsTab != modelsTabDownloadable {
		t.Fatalf("after clicking downloadable tab: modelsTab = %d, want %d", s.modelsTab, modelsTabDownloadable)
	}
	requireTexts(t, tt, l10n.TR("library.section.catalog_models"), l10n.TR("downloads.models.custom_url_fold"))
	requireNoTexts(t, tt, l10n.TR("models.section.installed_models"))

	s.selectPage("models")
	tt.Frame()
	if s.modelsTab != modelsTabRecommended {
		t.Fatalf("re-selecting models page: modelsTab = %d, want %d", s.modelsTab, modelsTabRecommended)
	}
	requireTexts(t, tt, l10n.TR("models.catalog.spot.primary_badge"))
}

func TestModelsPageEmptyStatesCrossNavAndScrollIsolation(t *testing.T) {
	s := readyState("models")
	tt := renderThemed(s.view, 1280, 1200)
	tt.Frame()

	requireTexts(t, tt, l10n.TR("models.recommended.empty_title"))
	click(t, tt, l10n.TR("models.catalog.browse_all"))
	tt.Frame()
	if s.modelsTab != modelsTabDownloadable {
		t.Fatalf("recommended empty browse-all: modelsTab = %d, want %d", s.modelsTab, modelsTabDownloadable)
	}
	requireTexts(t, tt, l10n.TR("models.catalog.empty_title"), l10n.TR("downloads.models.custom_url_fold"))

	click(t, tt, l10n.TR("models.tab.installed"))
	tt.Frame()
	requireTexts(t, tt, l10n.TR("models.empty.no_models"))
	click(t, tt, l10n.TR("overview.action.view_recommendations"))
	tt.Frame()
	if s.selected != "models" || s.modelsTab != modelsTabRecommended {
		t.Fatalf("installed empty view-recommendations: page=%q tab=%d, want models/%d", s.selected, s.modelsTab, modelsTabRecommended)
	}

	s.modelsTab = modelsTabRecommended
	recScroll := s.pageScroll()
	s.modelsTab = modelsTabInstalled
	instScroll := s.pageScroll()
	s.modelsTab = modelsTabDownloadable
	dlScroll := s.pageScroll()
	if recScroll == instScroll || recScroll == dlScroll || instScroll == dlScroll {
		t.Fatalf("expected distinct scroll states per models tab: rec=%p inst=%p dl=%p", recScroll, instScroll, dlScroll)
	}

	s.device.Snapshot = json.RawMessage(`{"platform":"Darwin","architecture":"arm64","apple_silicon":true,"memory_total_bytes":51539607552,"models_disk_free_bytes":214748364800,"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}}`)
	s.selected, s.modelsTab = "overview", modelsTabRecommended
	tt.Frame()
	click(t, tt, l10n.TR("models.catalog.browse_all")+" →")
	tt.Frame()
	if s.selected != "models" || s.modelsTab != modelsTabDownloadable {
		t.Fatalf("overview browse-all: page=%q tab=%d, want models/%d", s.selected, s.modelsTab, modelsTabDownloadable)
	}

	s.resetWorkspace()
	if s.modelsTab != modelsTabRecommended {
		t.Fatalf("resetWorkspace modelsTab = %d, want %d", s.modelsTab, modelsTabRecommended)
	}

	// Benchmark onboarding "Use Existing Assets" jumps straight to the Installed tab.
	s.selected, s.benchFlowOpen, s.modelsTab = "benchmarks", true, modelsTabRecommended
	s.task.stage = "prepare_candidate"
	s.registry = core.Registry{Engines: []core.EngineAsset{{Name: "llama-cpp", Family: "llama-cpp", Path: "/engines/llama-server"}}}
	tt.Frame()
	click(t, tt, l10n.TR("onboarding.assets.use_existing"))
	tt.Frame()
	if s.selected != "models" || s.modelsTab != modelsTabInstalled {
		t.Fatalf("onboarding use-existing: page=%q tab=%d, want models/%d", s.selected, s.modelsTab, modelsTabInstalled)
	}
	requireRole(t, tt, ui.RoleButton, l10n.TR("models.action.add_model_dir"))
}

func TestRemoteModelsPageTabsDefaultRecommended(t *testing.T) {
	s := remoteFormTestState("models", true)
	node := &s.nodes.snapshots[0]
	node.Record.DisplayName = "Win RTX 5090"
	node.Record.Platform = "windows/amd64"
	node.DeviceSnapshot.Snapshot = json.RawMessage(`{"hardware":{"platform":"Windows","architecture":"amd64","memory_total_bytes":68719476736,"models_disk_free_bytes":549755813888,"gpu":{"devices":[{"vendor":"NVIDIA","name":"RTX 5090","memory_total_bytes":34359738368,"compute_capability":"12.0"}]}}}`)
	node.AssetsSnapshot.Snapshot = json.RawMessage(`{"definition":"asset-scan.v1","models":[{"path":"C:\\models\\Qwen3-8B.gguf","name":"Qwen3-8B.gguf","format":"gguf","size_bytes":5368709120,"context_length":32768,"available":true}],"engines":[],"roots":[{"path":"C:\\models","kind":"models","disk_usage_bytes":5368709120,"disk_free_bytes":549755813888}],"model_requests_sent":0}`)
	node.Downloads = []core.RemoteDownloadTask{{
		TaskID: "rdl-1", Kind: "model", Title: "Qwen3-14B", Source: "modelscope", State: "downloading",
		DownloadedBytes: 2 << 20, TotalBytes: 32 << 20, BytesPerSecond: 1 << 20,
	}}

	tt := renderThemed(s.view, 1280, 1800)
	tt.Frame()
	requireTexts(t, tt, l10n.TR("models.tab.recommended"), l10n.TR("models.catalog.spot.primary_badge"))
	requireNoTexts(t, tt, l10n.TR("models.section.installed_models"))
	ttRemotePage := testUI(func(c *ui.Context) {
		c.SetTheme(studioTheme(c))
		s.modelsPageView(c)
	}, 1120, 1800)
	for _, acc := range ttRemotePage.AccessAll() {
		if acc.Role == ui.RoleText && strings.Contains(acc.Name, "·") {
			t.Fatalf("unexpected middle dot U+00B7 in remote modelsPageView visible text: %q", acc.Name)
		}
	}

	click(t, tt, l10n.TR("models.tab.installed"))
	tt.Frame()
	requireTexts(t, tt, l10n.TR("models.section.installed_models"), "Qwen3-8B.gguf")

	click(t, tt, l10n.TR("models.tab.downloadable"))
	tt.Frame()
	requireTexts(t, tt, l10n.TR("library.section.catalog_models"), l10n.TRf("nodes.lib.custom_url_fold", "node", "Win RTX 5090"))

	offline := remoteFormTestState("models", false)
	offline.nodes.snapshots[0].Record = core.NodeRecord{NodeID: "node-off", DisplayName: "Offline Box", Platform: "linux/amd64"}
	offline.nodes.activeID = "node-off"
	ttOff := renderThemed(offline.view, 1280, 1200)
	ttOff.Frame()
	requireTexts(t, ttOff, l10n.TR("nodes.lib.rec_unavailable"))
	click(t, ttOff, l10n.TR("models.tab.downloadable"))
	ttOff.Frame()
	requireTexts(t, ttOff, l10n.TR("models.catalog.empty_title"), l10n.TR("models.catalog.offline_desc"))
	requireNoTexts(t, ttOff, l10n.TR("nodes.remote.library_empty"), l10n.TR("models.catalog.empty_desc"))
}
