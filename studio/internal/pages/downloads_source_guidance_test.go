package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func findCatalogModelByMirrorPresence(t *testing.T, wantMirror bool) core.CatalogEntry {
	t.Helper()
	for _, entry := range core.Catalog() {
		if entry.Kind != core.CatalogModel || !entry.Downloadable() || entry.Format == "strata_pack" {
			continue
		}
		if !isHuggingFaceURL(entry.URL) {
			continue
		}
		hasMirror := strings.TrimSpace(entry.MirrorURL) != ""
		if hasMirror == wantMirror {
			return entry
		}
	}
	t.Fatalf("catalog missing model entry with wantMirror=%v", wantMirror)
	return core.CatalogEntry{}
}

func TestDownloadErrorViewSuppressesCLIBlockedForKnownDownloadFailure(t *testing.T) {
	hfOnlyEntry := findCatalogModelByMirrorPresence(t, false)
	for _, loc := range []string{l10n.LanguageZhHans, l10n.LanguageEn} {
		t.Run(loc, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(loc))
			s := readyState("models")
			s.downloads = []core.DownloadTask{{
				TaskId:      "dl-hf-timeout",
				Kind:        "model",
				DisplayName: hfOnlyEntry.Title,
				OutName:     "kitani-q4km",
				SourceUrl:   hfOnlyEntry.URL,
				State:       "failed",
				TotalBytes:  ptr(hfOnlyEntry.Bytes),
				Error: &core.ApiError{
					Code:        "cli_blocked",
					Message:     l10n.TR("core.err.cli_blocked"),
					Limitations: []string{"model_acquire_incomplete"},
					Details: map[string]any{
						"failure_stage": "download_open",
						"failure_cause": "network_timeout",
						"detail":        "model acquisition failed: model_acquire_incomplete (network_timeout)",
					},
				},
			}}

			tt := testUI(s.view, 1280, 960)
			tt.Frame()
			settleMotion(tt)

			if _, leaked := tt.Find(l10n.TR("err.cli_blocked")); leaked {
				t.Fatalf("download error view must not show generic cli_blocked copy when a known download error is present")
			}
			requireFind(t, tt, l10n.TR("err.model_acquire_incomplete"))
			requireFind(t, tt, l10n.TR("err.network_timeout"))
			requireFind(t, tt, l10n.TRf("downloads.error.failure_stage", "stage", l10n.TR("downloads.failure_stage.download_open")))
			requireFind(t, tt, "model acquisition failed: model_acquire_incomplete (network_timeout)")

			remoteText := remoteDownloadErrorText(s.downloads[0].Error)
			if strings.Contains(remoteText, l10n.TR("err.cli_blocked")) {
				t.Fatalf("remoteDownloadErrorText leaked generic cli_blocked: %q", remoteText)
			}
			if !strings.Contains(remoteText, l10n.TR("err.model_acquire_incomplete")) || !strings.Contains(remoteText, l10n.TR("err.network_timeout")) {
				t.Fatalf("remoteDownloadErrorText missing download/timeout cause: %q", remoteText)
			}

			// Bare cli_blocked without known limitations or cause still keeps its fallback headline.
			bareHead, _ := resolveDownloadErrorHeadline(core.Err("cli_blocked"), nil, map[string]bool{}, "")
			if bareHead != l10n.TR("err.cli_blocked") {
				t.Fatalf("bare cli_blocked headline = %q, want %q", bareHead, l10n.TR("err.cli_blocked"))
			}

			// Directory listing stage resolves cleanly.
			if got := downloadFailureStageLabel("listing"); got != l10n.TR("downloads.failure_stage.listing") {
				t.Fatalf("listing stage label = %q, want %q", got, l10n.TR("downloads.failure_stage.listing"))
			}
		})
	}
}

func TestHuggingFaceOnlyModelNoticesAndFailureGuidance(t *testing.T) {
	t.Cleanup(l10n.SetTestLocale(l10n.LanguageZhHans))
	hfOnlyEntry := findCatalogModelByMirrorPresence(t, false)
	mirroredEntry := findCatalogModelByMirrorPresence(t, true)

	if !isHuggingFaceOnlyCatalogEntry(hfOnlyEntry) {
		t.Fatalf("expected %s to be classified as Hugging Face only", hfOnlyEntry.ID)
	}
	if isHuggingFaceOnlyCatalogEntry(mirroredEntry) {
		t.Fatalf("expected %s with mirror %q not to be Hugging Face only", mirroredEntry.ID, mirroredEntry.MirrorURL)
	}

	// 1. Model detail drawer shows direct HF-only notice when no ModelScope mirror exists.
	sDrawer := readyState("models")
	dlUI := sDrawer.ensureDownloadsUI()
	dlUI.modelSource = core.DownloadSourceModelScope
	dlUI.openModelDrawer(hfOnlyEntry.ID)
	ttDrawer := testUI(func(c *ui.Context) { sDrawer.downloadsModelDrawer(c) }, 1120, 820)
	ttDrawer.Frame()
	settleMotion(ttDrawer)
	requireFind(t, ttDrawer, l10n.TR("downloads.model_drawer.hf_only_notice"))

	dlUI.openModelDrawer(mirroredEntry.ID)
	ttDrawer.Frame()
	settleMotion(ttDrawer)
	if _, found := ttDrawer.Find(l10n.TR("downloads.model_drawer.hf_only_notice")); found {
		t.Fatal("mirrored catalog model must not show HF-only notice")
	}

	// 2. Unified catalog family card and family drawer show HF-only badge and notice.
	hfOnlyVar := inferyard.ModelCatalogVariant{
		ID: hfOnlyEntry.ID, Format: hfOnlyEntry.Format, Quantization: hfOnlyEntry.Quantization,
		Engine: "llama-cpp", DownloadBytes: hfOnlyEntry.Bytes, RecommendedContext: 8192,
		URL: hfOnlyEntry.URL,
		Fit: inferyard.ModelCatalogFit{Level: "fits", Backend: "metal", ReasonCode: "fits_recommended_context", MemUsedBytes: 1 << 30, MemCapBytes: 8 << 30, MemRatio: 0.2},
	}
	fam := inferyard.ModelCatalogFamily{
		ID: "fam-hf-only", Title: "HF-Only Test Family", Publisher: "Kitani", Architecture: "MoE",
		Params: "35B-A3B", CurationTier: "verified", BestVariant: hfOnlyVar, Variants: []inferyard.ModelCatalogVariant{hfOnlyVar},
	}
	sCat := readyState("models")
	catUI := sCat.ensureModelCatalogUI()
	srcPref := core.DownloadSourceModelScope
	ttCard := testUI(func(c *ui.Context) {
		sCat.renderCatalogFamilyCard(c, fam, unifiedCatalogOpts{nodeKey: "local", source: &srcPref})
	}, 900, 600)
	ttCard.Frame()
	requireFind(t, ttCard, l10n.TR("models.catalog.hf_only_badge"))

	ttFamDrawer := testUI(func(c *ui.Context) {
		sCat.renderModelFamilyDrawerBody(c, catUI, fam, hfOnlyVar, "local")
	}, 600, 800)
	ttFamDrawer.Frame()
	settleMotion(ttFamDrawer)
	requireFind(t, ttFamDrawer, l10n.TR("models.catalog.hf_only_badge"))
	requireFind(t, ttFamDrawer, l10n.TR("downloads.model_drawer.hf_only_notice"))

	// 3. Failed HF-only download task shows HF-only badge, proxy guidance, and Configure Proxy button.
	sDL := readyState("models")
	sDL.downloads = []core.DownloadTask{{
		TaskId: "dl-hf-only-1", Kind: "model", DisplayName: hfOnlyEntry.Title, OutName: "hf-only",
		SourceUrl: hfOnlyEntry.URL, State: "failed", TotalBytes: ptr(hfOnlyEntry.Bytes),
		Error: &core.ApiError{
			Code: "cli_blocked", Limitations: []string{"model_acquire_incomplete"},
			Details: map[string]any{"failure_stage": "download_open", "failure_cause": "network_timeout"},
		},
	}}
	ttDL := testUI(sDL.view, 1280, 960)
	ttDL.Frame()
	settleMotion(ttDL)
	requireFind(t, ttDL, l10n.TR("models.catalog.hf_only_badge"))
	requireFind(t, ttDL, l10n.TR("downloads.model.hf_only_proxy_hint.unconfigured"))
	click(t, ttDL, l10n.TRf("downloads.polystrata.proxy_hint.action_label", "taskId", "dl-hf-only-1"))
	ttDL.Frame()
	if sDL.selected != "settings" {
		t.Fatalf("clicking Configure Proxy routed to %q, want settings", sDL.selected)
	}

	// 4. Configured proxy switches hint to configured-proxy check; mirrored HF task suggests ModelScope; ModelScope task shows no HF hint.
	if got := modelDownloadSourceHint(sDL.downloads[0], true); got != l10n.TR("downloads.model.hf_only_proxy_hint.configured") {
		t.Fatalf("configured HF-only hint = %q", got)
	}
	mirroredTask := sDL.downloads[0]
	mirroredTask.SourceUrl = mirroredEntry.URL
	if got := modelDownloadSourceHint(mirroredTask, false); got != l10n.TR("downloads.model.hf_mirror_hint") {
		t.Fatalf("mirrored HF timeout hint = %q", got)
	}
	msTask := sDL.downloads[0]
	msTask.SourceUrl = mirroredEntry.MirrorURL
	if got := modelDownloadSourceHint(msTask, false); got != "" {
		t.Fatalf("ModelScope task should not emit HF hint, got %q", got)
	}

	// 5. Unmatched custom HF URL (e.g. /resolve/...?download=true or non-catalog URL) must NOT claim "no ModelScope mirror" or render the HF-only badge.
	customHFURL := strings.Replace(mirroredEntry.URL, "/blob/", "/resolve/", 1) + "?download=true"
	customTask := sDL.downloads[0]
	customTask.TaskId = "dl-custom-hf"
	customTask.SourceUrl = customHFURL
	customTask.RequestedSourceUrl = ""
	if got := modelDownloadSourceHint(customTask, false); got != l10n.TR("downloads.model.hf_proxy_hint.unconfigured") {
		t.Fatalf("custom HF unconfigured hint = %q, want neutral HF proxy hint", got)
	}
	if got := modelDownloadSourceHint(customTask, true); got != l10n.TR("downloads.model.hf_proxy_hint.configured") {
		t.Fatalf("custom HF configured hint = %q, want neutral HF configured proxy hint", got)
	}
	sCustom := readyState("models")
	sCustom.downloads = []core.DownloadTask{customTask}
	ttCustom := testUI(sCustom.view, 1280, 960)
	ttCustom.Frame()
	settleMotion(ttCustom)
	if _, leakedBadge := ttCustom.Find(l10n.TR("models.catalog.hf_only_badge")); leakedBadge {
		t.Fatal("unmatched custom HF URL must not render confirmed HF-only badge")
	}

	// 6. Remote HF-only timeout using exact Python worker JSON error frame emits remote HF-only hint; mirrored or unmatched custom URL does not.
	var workerErr core.ApiError
	if err := json.Unmarshal(
		[]byte(`{"code":"model_acquire_incomplete","message":"model_acquire_incomplete","details":{"failure_stage":"download_open","failure_cause":"network_timeout"}}`),
		&workerErr,
	); err != nil {
		t.Fatalf("unmarshal worker error frame: %v", err)
	}
	remoteHFOnly := core.RemoteDownloadTask{
		TaskID: "r-1", Kind: "model", Source: core.DownloadSourceHuggingFace, SourceURL: hfOnlyEntry.URL,
		State: "failed", Error: &workerErr,
	}
	if got := remoteModelDownloadHFOnlyHint(remoteHFOnly); got != l10n.TR("downloads.model.hf_only_remote_hint") {
		t.Fatalf("remote HF-only hint = %q", got)
	}
	if errText := remoteDownloadErrorText(remoteHFOnly.Error); !strings.Contains(errText, l10n.TR("err.network_timeout")) {
		t.Fatalf("remoteDownloadErrorText from worker frame missing network_timeout: %q", errText)
	}
	remoteMirrored := remoteHFOnly
	remoteMirrored.SourceURL = mirroredEntry.URL
	if got := remoteModelDownloadHFOnlyHint(remoteMirrored); got != "" {
		t.Fatalf("remote mirrored task should not emit HF-only hint, got %q", got)
	}
	remoteCustom := remoteHFOnly
	remoteCustom.SourceURL = customHFURL
	if got := remoteModelDownloadHFOnlyHint(remoteCustom); got != "" {
		t.Fatalf("remote unmatched custom HF URL should not claim no ModelScope mirror, got %q", got)
	}
}
