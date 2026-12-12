package pages

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/internal/community"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func shareFixture(t *testing.T) *viewState {
	t.Helper()
	t.Setenv("INFERYARD_AUTH_PATH", filepath.Join(t.TempDir(), "auth.json"))
	t.Setenv("INFERYARD_SUPABASE_URL", "http://127.0.0.1:1")
	t.Setenv("INFERYARD_SUPABASE_PUBLISHABLE_KEY", "test")
	idx, err := inferyard.ParseStudioReport(reportFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	run := &idx.Runs[0]
	run.Source = core.ReportSource{RunID: "run-01", Path: writeSealedRunDirForTest(t, true)}
	run.Model, run.Profile.Title = "SmolLM2 135M Instruct", ptr("SmolLM2 135M Instruct Q4_K_M")
	run.Facets.BundleLabel = "zh-core-v3 · 3.1.0"
	run.Profile.Machine.CPU = ptr("Apple M4")
	run.Profile.Engine.Family = ptr("llama-cpp")
	run.ContextSize = ptr(int64(8192))
	s := readyState("reports")
	s.ctx = t.Context()
	s.openedReport = &reportViewState{reference: "20261212-zh-core", index: &idx}
	return s
}

func signInSharer(t *testing.T, login string) {
	t.Helper()
	raw, err := json.Marshal(community.Credentials{
		SchemaVersion: 1, SupabaseURL: community.SupabaseURL(), UserID: "id-" + login,
		GitHubLogin: login, AccessToken: "test-" + login,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(community.AuthCredentialsPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func shareSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("STUDIO_SNAPSHOT_DIR"); dir != "" {
		settleFrames(tt)
		saveTesterPNG(t, tt, filepath.Join(dir, name+".png"))
	}
}

func TestCommunityPushLayout(t *testing.T) {
	s := shareFixture(t)
	tt := renderThemed(s.view, 1120, 770)
	settleFrames(tt)
	requireFind(t, tt, l10n.TR("settings.community.sign_in"))
	shareSnapshot(t, tt, "signed-out")
	signInSharer(t, "")
	settleFrames(tt)
	requireFind(t, tt, l10n.TR("settings.community.sign_in"))
	requireNoTexts(t, tt, l10n.TR("reports.community.share_button"))
	signInSharer(t, "alex-lab")
	tt.Frame()
	settleFrames(tt)
	attribution := l10n.TRf("reports.community.public_attribution", "login", "alex-lab")
	requireTexts(t, tt, l10n.TR("reports.community.share_button"), attribution)
	shareSnapshot(t, tt, "report")
	click(t, tt, l10n.TR("reports.community.visibility_anonymous"))
	settleFrames(tt)
	requireNoTexts(t, tt, attribution)
	click(t, tt, l10n.TR("reports.community.visibility_public"))
	settleFrames(tt)
	requireFind(t, tt, attribution)
	click(t, tt, l10n.TR("reports.community.add_note"))
	settleFrames(tt)
	tt.Type("Metal · 8K")
	tt.Frame()
	shareSnapshot(t, tt, "note")
	tt.SetDark(true)
	tt.SetSize(890, 736)
	settleFrames(tt)
	shareSnapshot(t, tt, "compact-dark")
	longLogin := strings.Repeat("w", 39)
	signInSharer(t, longLogin)
	settleFrames(tt)
	requireFind(t, tt, l10n.TRf("reports.community.public_attribution", "login", longLogin))
	assertNoVisibleControlOverflowsWidth(t, tt, 890)
	shareSnapshot(t, tt, "long-login")
	signInSharer(t, "alex-lab")
	restore := l10n.SetTestLocale(l10n.LanguageEn)
	defer restore()
	tt.SetLocale(l10n.LanguageEn)
	settleFrames(tt)
	shareSnapshot(t, tt, "english-dark")
	tt = newResilienceTester(l10n.LanguageEn, core.FontSizeLarger, s.view, 920, 750)
	settleFrames(tt)
	shareSnapshot(t, tt, "english-large")
	assertNoVisibleControlOverflowsWidth(t, tt, 920)
}

func shareUpdates(s *viewState) <-chan func() {
	pending := make(chan func(), 4)
	s.updateWindow = func(fn func()) { pending <- fn }
	return pending
}

func waitShareUpdate(t *testing.T, pending <-chan func()) {
	t.Helper()
	select {
	case update := <-pending:
		update()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for share update")
	}
}

func TestCommunityPushOneClick(t *testing.T) {
	s := shareFixture(t)
	requests := make(chan community.SubmissionPayload, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/functions/v1/inferyard-submit" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-alex-lab" {
			t.Errorf("unexpected submission request %v", r.URL)
		}
		var body community.SubmissionPayload
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"outcome":"created","submission_id":7,"status":"pending","visibility":"public"}`))
	}))
	defer server.Close()
	t.Setenv("INFERYARD_SUPABASE_URL", server.URL)
	signInSharer(t, "alex-lab")
	pending := shareUpdates(s)
	tt := renderThemed(s.view, 1120, 770)
	settleFrames(tt)
	push := l10n.TR("reports.community.share_button")
	click(t, tt, push)
	settleFrames(tt)
	if _, ok := tt.AccessByRole(ui.RoleButton, push); ok {
		t.Fatal("push button should not be active")
	}
	requireFind(t, tt, l10n.TR("reports.community.submitting"))
	shareSnapshot(t, tt, "submitting")
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireTexts(t, tt, l10n.TR("reports.community.status_created"), l10n.TR("reports.community.pending"), l10n.TR("reports.community.open_me"))
	if _, ok := tt.AccessByRole(ui.RoleButton, push); ok {
		t.Fatal("push button should not be active")
	}
	if len(requests) != 1 {
		t.Fatalf("got %d requests, expected one", len(requests))
	}
	p := <-requests
	if p.Visibility != "public" || p.Note != "" || p.PassRate == nil || p.Total == nil || *p.Total != 13 || strings.Contains(p.ModelSourceRef, "/Users/") {
		t.Fatalf("wrong submission %+v", p)
	}
	shareSnapshot(t, tt, "submitted")
}

func TestCommunityPushAnonymousRetryAndDuplicate(t *testing.T) {
	s := shareFixture(t)
	requests := make(chan community.SubmissionPayload, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body community.SubmissionPayload
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		if len(requests) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limit_exceeded"}`))
			return
		}
		_, _ = w.Write([]byte(`{"outcome":"duplicate","submission_id":8,"status":"approved","visibility":"public"}`))
	}))
	defer server.Close()
	t.Setenv("INFERYARD_SUPABASE_URL", server.URL)
	signInSharer(t, "alex-lab")
	pending := shareUpdates(s)
	tt := renderThemed(s.view, 1120, 770)
	settleFrames(tt)
	click(t, tt, l10n.TR("reports.community.visibility_anonymous"))
	click(t, tt, l10n.TR("reports.community.add_note"))
	settleFrames(tt)
	tt.Type("Metal · 8K")
	settleFrames(tt)
	requireFind(t, tt, "10 / 280")
	shareSnapshot(t, tt, "anonymous")
	click(t, tt, l10n.TR("reports.community.share_button"))
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireTexts(t, tt, l10n.TR("reports.community.error_limit"), "10 / 280")
	requireNoTexts(t, tt, "rate_limit_exceeded")
	shareSnapshot(t, tt, "retry")
	click(t, tt, l10n.TR("reports.community.retry"))
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireTexts(t, tt, l10n.TR("reports.community.status_duplicate"), l10n.TR("reports.community.approved"))
	requireNoTexts(t, tt, l10n.TR("reports.community.visibility_anonymous"))
	shareSnapshot(t, tt, "duplicate")
	if len(requests) != 2 {
		t.Fatalf("expected two attempts, got %d", len(requests))
	}
	for range 2 {
		if body := <-requests; body.Visibility != "anonymous" || body.Note != "Metal · 8K" {
			t.Fatalf("lost draft on submission: %q %q", body.Visibility, body.Note)
		}
	}
}

func TestCommunityPushRunAndAccountIsolation(t *testing.T) {
	s := shareFixture(t)
	second := s.openedReport.index.Runs[0]
	second.Source.Path, second.Source.RunID = writeSealedRunDirForTest(t, false), "run-02"
	second.Facets.BundleLabel = "zh-smoke-v3 · 3.0.0"
	s.openedReport.index.Runs = append(s.openedReport.index.Runs, second)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body community.SubmissionPayload
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Suite != "zh-smoke" {
			t.Errorf("expected selected smoke run, got %q (%v)", body.Suite, err)
		}
		_, _ = w.Write([]byte(`{"outcome":"created","submission_id":9,"status":"pending","visibility":"public"}`))
	}))
	defer server.Close()
	t.Setenv("INFERYARD_SUPABASE_URL", server.URL)
	signInSharer(t, "alex-lab")
	pending := shareUpdates(s)
	tt := renderThemed(s.view, 1180, 820)
	settleFrames(tt)
	push, done := l10n.TR("reports.community.share_button"), l10n.TR("reports.community.status_created")
	click(t, tt, l10n.TR("reports.detail.next_run"))
	settleFrames(tt)
	shareSnapshot(t, tt, "batch")
	click(t, tt, push)
	click(t, tt, l10n.TR("reports.detail.prev_run"))
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireFind(t, tt, push)
	requireNoTexts(t, tt, done)
	click(t, tt, l10n.TR("reports.detail.next_run"))
	settleFrames(tt)
	requireFind(t, tt, done)
	signInSharer(t, "other-user")
	settleFrames(tt)
	requireTexts(t, tt, push, l10n.TRf("reports.community.public_attribution", "login", "other-user"))
	requireNoTexts(t, tt, done, l10n.TRf("reports.community.public_attribution", "login", "alex-lab"))
}

func TestCommunityPushHistoryAndCompletion(t *testing.T) {
	s := shareFixture(t)
	report := s.openedReport
	run := report.index.Runs[0]
	raw, err := json.Marshal(report.index)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(run.Source.Path, "report", "studio.json"), raw)
	s.openedReport = nil
	s.selected, s.benchFlowOpen = "benchmarks", true
	s.task.stage, s.task.runs, s.task.report = "done", []string{run.Source.Path}, report.reference
	s.history.StandaloneRuns = []core.RunSummary{{
		RunId: run.Source.RunID, Path: run.Source.Path, ModelName: &run.Model, Bundle: ptr("zh-core-v3"), Engine: ptr("llama.cpp"), Backend: ptr("metal"),
		Sealed: true, Status: "complete", Score: &core.RunScore{Passed: 7, Valid: 13, Rate: ptr(7.0 / 13)},
		StartedAt: ptr("2026-12-12T02:00:00Z"), FinishedAt: ptr("2026-12-12T02:01:10Z"),
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"outcome":"created","submission_id":7,"status":"pending","visibility":"public"}`))
	}))
	defer server.Close()
	t.Setenv("INFERYARD_SUPABASE_URL", server.URL)
	signInSharer(t, "alex-lab")
	pending := shareUpdates(s)
	tt := renderThemed(s.view, 1120, 760)
	settleFrames(tt)
	push, done := l10n.TR("reports.community.share_button"), l10n.TR("reports.community.status_created")
	requireFind(t, tt, push)
	shareSnapshot(t, tt, "completed")
	s.benchFlowOpen, s.benchmarksTab = false, benchmarksTabHistory
	s.openHistoryRunDetail(run.Source.Path)
	settleFrames(tt)
	requireFind(t, tt, push)
	shareSnapshot(t, tt, "history")
	click(t, tt, push)
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireFind(t, tt, done)
	s.historyDetailPath = ""
	s.selected, s.openedReport = "reports", report
	settleFrames(tt)
	requireFind(t, tt, done)
}

func TestCommunityPushValidatesNoteAndEvidence(t *testing.T) {
	s := shareFixture(t)
	signInSharer(t, "alex-lab")
	pending := shareUpdates(s)
	tt := renderThemed(s.view, 1120, 760)
	settleFrames(tt)
	click(t, tt, l10n.TR("reports.community.add_note"))
	settleFrames(tt)
	tt.Type(strings.Repeat("😀", 140) + "A")
	tt.Frame()
	tt.Frame()
	push := l10n.TR("reports.community.share_button")
	requireFind(t, tt, "281 / 280")
	if btn, ok := tt.AccessByRole(ui.RoleButton, push); !ok || !btn.Disabled {
		t.Fatal("over-limit note should block submission instead of being truncated")
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	tt.Frame()
	requireFind(t, tt, "280 / 280")
	path := filepath.Join(s.openedReport.index.Runs[0].Source.Path, "events.jsonl")
	if err := os.WriteFile(path, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	click(t, tt, push)
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireTexts(t, tt, l10n.TR("reports.community.error_evidence"), "280 / 280")
	requireNoTexts(t, tt, "original_evidence_hash_mismatch")
}

func TestCommunityPushResolvesRelativeSourcesAndChecksManifest(t *testing.T) {
	s := shareFixture(t)
	svc, dir := reportFixtureService(t)
	s.service = svc
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	run := s.openedReport.index.Runs[0]
	run.Source.Path = "run-01"
	if got := s.resolveLocalRunDirForReport(filepath.Base(dir), run); got != filepath.Join(dir, "run-01") {
		t.Fatalf("resolved a run outside the report directory: %q", got)
	}
	for _, ref := range []string{dir, filepath.Base(dir)} {
		for _, path := range []string{"../another-run", "runs/../../outside"} {
			run.Source.Path = path
			if got := s.resolveLocalRunDirForReport(ref, run); got != "" {
				t.Errorf("relative source %q escaped %q: %q", path, ref, got)
			}
		}
	}
	run.Source.Path = writeSealedRunDirForTest(t, true)
	src := shareSource{dir: run.Source.Path, reportRun: &run}
	other, err := community.ManifestSHA256(writeSealedRunDirForTest(t, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, problem := src.submit(t.Context(), shareKey{project: community.SupabaseURL(), userID: "alex", manifest: other}, "public", ""); problem != "reports.community.error_changed" {
		t.Fatalf("expected changed manifest to block submission, got %q", problem)
	}
}

func TestCommunityPushRejectsRelativeSymlinkOutsideReport(t *testing.T) {
	s := shareFixture(t)
	run := s.openedReport.index.Runs[0]
	dir := t.TempDir()
	if err := os.Symlink(run.Source.Path, filepath.Join(dir, "run-link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	run.Source.Path = "run-link"
	if got := s.resolveLocalRunDirForReport(dir, run); got != "" {
		t.Fatalf("relative symlink resolved to a run outside the report: %q", got)
	}
}

func TestCommunityPushDoesNotTreatBrokenResponseAsSuccess(t *testing.T) {
	s := shareFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"outcome":"created",`))
	}))
	defer server.Close()
	t.Setenv("INFERYARD_SUPABASE_URL", server.URL)
	signInSharer(t, "alex")
	pending := shareUpdates(s)
	tt := renderThemed(s.view, 1120, 770)
	settleFrames(tt)
	click(t, tt, l10n.TR("reports.community.share_button"))
	waitShareUpdate(t, pending)
	settleFrames(tt)
	requireTexts(t, tt, l10n.TR("reports.community.error_response"), l10n.TR("reports.community.open_me"), l10n.TR("reports.community.retry"))
	requireNoTexts(t, tt, l10n.TR("reports.community.status_created"), l10n.TR("reports.community.error_network"))
	shareSnapshot(t, tt, "invalid-receipt")
}
