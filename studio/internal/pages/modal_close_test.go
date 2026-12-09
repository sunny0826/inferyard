package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func strPtr(v string) *string { return &v }

func TestDetailCaseDrawerCloseButtonClosesModal(t *testing.T) {
	s := readyState("benchmarks")
	s.detailCaseID = "instruction-02"
	detail := &core.RunTaskDetail{
		Progress: &core.RunProgress{
			Cases: []core.CaseProgress{
				{CaseId: "instruction-01", State: "completed", Prompt: strPtr("Prompt 1"), Response: strPtr("Answer 1")},
				{CaseId: "instruction-02", State: "completed", Prompt: strPtr("Prompt 2"), Response: strPtr("Answer 2")},
			},
		},
	}
	tt := renderThemed(func(c *ui.Context) {
		s.detailCaseDrawer(c, detail)
	}, 1024, 768)
	requireFind(t, tt, "instruction-02")

	click(t, tt, l10n.TR("common.close"))
	tt.Frame()
	if s.detailCaseID != "" {
		t.Fatalf("detailCaseID = %q after clicking close button, want empty", s.detailCaseID)
	}
	if _, ok := tt.Find("instruction-02"); ok {
		t.Fatal("case detail modal remained visible after clicking close button")
	}
}

func TestReportCaseDrawerCloseButtonClosesModal(t *testing.T) {
	s := readyState("reports")
	report := &reportViewState{detailCaseOpen: true, detailCaseIndex: 0}
	run := core.ReportRun{
		Source: core.ReportSource{RunID: "run-1"},
		Requests: []core.ReportRequest{
			{CaseID: "instruction-02", State: "completed", Prompt: strPtr("Prompt 2"), Response: strPtr("Answer 2")},
		},
	}
	tt := renderThemed(func(c *ui.Context) {
		s.reportCaseDrawer(c, report, run)
	}, 1024, 768)
	requireFind(t, tt, "instruction-02")

	click(t, tt, l10n.TR("common.close"))
	tt.Frame()
	if report.detailCaseOpen || report.detailCaseIndex != -1 {
		t.Fatalf("report drawer state = (open=%v, idx=%d) after clicking close button, want (false, -1)", report.detailCaseOpen, report.detailCaseIndex)
	}
	if _, ok := tt.Find("instruction-02"); ok {
		t.Fatal("report case modal remained visible after clicking close button")
	}
}

func TestDestructivePopconfirmDismissAndConfirmButtonsWork(t *testing.T) {
	s := readyState("models")
	opt := destructiveOption{
		kind:         destructiveKind("test-popconfirm"),
		id:           "item-1",
		label:        "Remove item",
		confirmLabel: "Confirm remove",
		dismissLabel: "Keep item",
		prompt:       "Remove this item?",
	}
	confirmedCount := 0
	tt := renderThemed(func(c *ui.Context) {
		if s.destructiveActionWithTrigger(c, opt, false, func(bool) ui.Element {
			return dangerButton(c, opt.label)
		}) {
			confirmedCount++
		}
	}, 960, 640)

	click(t, tt, opt.label)
	tt.Frame()
	requireFind(t, tt, opt.prompt)

	click(t, tt, opt.dismissLabel)
	tt.Frame()
	if s.pendingDestructive != (destructiveRequest{}) {
		t.Fatalf("pendingDestructive = %+v after dismiss, want zero", s.pendingDestructive)
	}
	if confirmedCount != 0 {
		t.Fatalf("confirmedCount = %d after dismiss, want 0", confirmedCount)
	}

	click(t, tt, opt.label)
	tt.Frame()
	requireFind(t, tt, opt.prompt)

	click(t, tt, opt.confirmLabel)
	tt.Frame()
	if confirmedCount != 1 {
		t.Fatalf("confirmedCount = %d after confirm, want 1", confirmedCount)
	}
	if s.pendingDestructive != (destructiveRequest{}) {
		t.Fatalf("pendingDestructive = %+v after confirm, want zero", s.pendingDestructive)
	}
}

func TestResumeDialogCloseButtonClosesCleanDialog(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		s := readyState("benchmarks")
		s.resumeSource = &core.RunSummary{RunId: "run-resume-1", Path: "/tmp/run-resume-1"}
		tt := renderThemed(func(c *ui.Context) {
			s.resumeDialog(c)
		}, 1024, 768)
		requireFind(t, tt, l10n.TR("dashboard.resume.close_button"))

		click(t, tt, l10n.TR("dashboard.resume.close_button"))
		tt.Frame()
		if s.resumeSource != nil {
			t.Fatalf("resumeSource = %+v after clicking close on clean dialog, want nil", s.resumeSource)
		}
	})

	t.Run("dirty_prompts_discard", func(t *testing.T) {
		s := readyState("benchmarks")
		s.resumeSource = &core.RunSummary{RunId: "run-resume-2", Path: "/tmp/run-resume-2"}
		s.endpoint = "http://127.0.0.1:8080"
		tt := renderThemed(func(c *ui.Context) {
			s.resumeDialog(c)
		}, 1024, 768)

		click(t, tt, l10n.TR("dashboard.resume.close_button"))
		tt.Frame()
		if !s.resumeDiscardConfirm || s.resumeSource == nil {
			t.Fatalf("dirty close state = (discard=%v, source=%v), want (true, non-nil)", s.resumeDiscardConfirm, s.resumeSource != nil)
		}
	})
}

func TestRemoteModelAndEngineDrawerCloseButtonsCloseDrawers(t *testing.T) {
	var modelEntry core.CatalogEntry
	for _, entry := range core.Catalog() {
		if entry.Kind == core.CatalogModel {
			modelEntry = entry
			break
		}
	}
	if modelEntry.ID == "" {
		t.Fatal("expected at least one catalog model entry")
	}

	node := core.NodeSnapshot{
		Record: core.NodeRecord{NodeID: "node-1", DisplayName: "Linux Box", OS: "linux", Arch: "amd64", Platform: "linux-x86_64"},
		Online: true,
	}

	t.Run("remote_model_drawer", func(t *testing.T) {
		s := readyState("models")
		s.nodes.remoteModelDetails = modelEntry.ID
		tt := renderThemed(func(c *ui.Context) {
			s.remoteModelDrawer(c, node, inferyard.AssetScan{})
		}, 1120, 800)
		requireFind(t, tt, l10n.TR("common.close"))

		click(t, tt, l10n.TR("common.close"))
		tt.Frame()
		if s.nodes.remoteModelDetails != "" {
			t.Fatalf("remoteModelDetails = %q after clicking close button, want empty", s.nodes.remoteModelDetails)
		}
	})

	t.Run("remote_engine_drawer", func(t *testing.T) {
		s := readyState("engines")
		platform := nodeTargetPlatform(node)
		s.nodes.catalog = []core.EngineFamilyCatalog{{
			ID: "llama-cpp", Name: "llama.cpp", Description: "Test remote engine",
			Releases: []core.EngineRelease{{
				ID: "rel-1", Version: "b1000", Channel: core.ReleaseStable, Recommended: true,
				Builds: []core.EnginePlatformBuild{{
					ID: "build-1", Platform: platform, Variant: "cpu", AcquireMode: core.EngineAcquireDirect,
					Artifacts: []core.EngineArtifact{{Role: "binary", Filename: "llama.tar.gz", URL: "https://example.invalid/llama.tar.gz"}},
				}},
			}},
		}}
		s.nodes.remoteEngineDetails = "llama-cpp"
		tt := renderThemed(func(c *ui.Context) {
			s.remoteEngineDrawer(c, node)
		}, 1120, 800)
		requireFind(t, tt, l10n.TR("common.close"))

		click(t, tt, l10n.TR("common.close"))
		tt.Frame()
		if s.nodes.remoteEngineDetails != "" {
			t.Fatalf("remoteEngineDetails = %q after clicking close button, want empty", s.nodes.remoteEngineDetails)
		}
	})
}
