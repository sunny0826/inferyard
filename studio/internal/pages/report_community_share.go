package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/catalog"
	"inferyard/studio/internal/community"
	"inferyard/studio/internal/core"
)

func parseBundleLabelParts(label string) (string, string) {
	raw := strings.TrimSpace(label)
	if suite, ver, ok := strings.Cut(raw, "·"); ok {
		return strings.TrimSpace(suite), strings.TrimSpace(ver)
	}
	if suite, ver, ok := strings.Cut(raw, "@"); ok {
		return strings.TrimSpace(suite), strings.TrimSpace(ver)
	}
	return raw, ""
}

func resolveLocalRunDirForReport(report *reportViewState, run core.ReportRun) string {
	if report == nil {
		return ""
	}
	if _, _, isRemote := remoteReportReferenceParts(report.reference); isRemote {
		return ""
	}
	rawPath := strings.TrimSpace(run.Source.Path)
	if rawPath == "" {
		return ""
	}
	if !filepath.IsAbs(rawPath) && report.reference != "" {
		rawPath = filepath.Join(report.reference, rawPath)
	}
	return filepath.Clean(rawPath)
}

var communitySupportedSuiteMajors = map[string]string{
	"zh-core":          "3",
	"zh-svg-pelican":   "1",
	"zh-context-speed": "2026",
	"zh-smoke":         "3",
}

func resolveCatalogBindingForRun(modelHint string) (string, string) {
	hint := strings.TrimSpace(modelHint)
	hintBase := strings.ToLower(filepath.Base(hint))
	doc, _, _, err := catalog.LoadBestCatalog()
	if err == nil && doc != nil {
		if id, ok := matchCatalogArtifact(doc, hint, hintBase); ok {
			return id, "catalog_matched"
		}
	}
	base := strings.TrimSuffix(filepath.Base(hint), filepath.Ext(hint))
	if base == "" || base == "." {
		base = "local-model"
	}
	if len(base) > 160 {
		base = base[:160]
	}
	return base, "unmatched_local"
}

func matchCatalogArtifact(doc *catalog.RawCatalog, hint, hintBase string) (string, bool) {
	for _, fam := range doc.Models {
		for _, art := range fam.Artifacts {
			if art.ID == hint {
				return art.ID, true
			}
			for _, src := range []*catalog.RawSource{art.Sources.HF, art.Sources.ModelScope} {
				if src != nil && src.Path != "" && strings.ToLower(filepath.Base(src.Path)) == hintBase {
					return art.ID, true
				}
			}
		}
	}
	return "", false
}

func readRunReasoningMode(runDir string) string {
	if raw, err := os.ReadFile(filepath.Join(runDir, "inputs.json")); err == nil {
		var inp struct {
			Documents struct {
				Config struct {
					Payload struct {
						Generation struct {
							ReasoningMode string `json:"reasoning_mode"`
						} `json:"generation"`
					} `json:"payload"`
				} `json:"config"`
			} `json:"documents"`
			Config struct {
				Generation struct {
					ReasoningMode string `json:"reasoning_mode"`
				} `json:"generation"`
			} `json:"config"`
		}
		if json.Unmarshal(raw, &inp) == nil {
			for _, cand := range []string{inp.Documents.Config.Payload.Generation.ReasoningMode, inp.Config.Generation.ReasoningMode} {
				if m := strings.ToLower(strings.TrimSpace(cand)); m == "on" || m == "off" {
					return m
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "config.json")); err == nil {
		var cfg struct {
			Generation struct {
				ReasoningMode string `json:"reasoning_mode"`
			} `json:"generation"`
		}
		if json.Unmarshal(raw, &cfg) == nil && strings.ToLower(strings.TrimSpace(cfg.Generation.ReasoningMode)) == "on" {
			return "on"
		}
	}
	return "off"
}

func readRunScorerVersion(runDir string) string {
	if raw, err := os.ReadFile(filepath.Join(runDir, "events.jsonl")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.Contains(line, `"request_scored"`) {
				continue
			}
			var ev struct {
				EventType string `json:"event_type"`
				Data      struct {
					ScorerVersion string `json:"scorer_version"`
				} `json:"data"`
			}
			if json.Unmarshal([]byte(line), &ev) == nil && ev.EventType == "request_scored" && strings.TrimSpace(ev.Data.ScorerVersion) != "" {
				return strings.TrimSpace(ev.Data.ScorerVersion)
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "summary.json")); err == nil {
		var sum struct {
			Selection struct {
				ScorerVersion string `json:"scorer_version"`
			} `json:"selection"`
		}
		if json.Unmarshal(raw, &sum) == nil && strings.TrimSpace(sum.Selection.ScorerVersion) != "" {
			return strings.TrimSpace(sum.Selection.ScorerVersion)
		}
	}
	return "phase2.v3"
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func extractRunSpeed(run core.ReportRun) (string, *float64) {
	tp := run.Dashboard.Throughput
	if tp == nil {
		return "decode_tps", nil
	}
	if tp.DecodeTokensPerSecond != nil && *tp.DecodeTokensPerSecond > 0 {
		v := *tp.DecodeTokensPerSecond
		return "decode_tps", &v
	}
	if tp.OutputTokensPerSecond != nil && *tp.OutputTokensPerSecond > 0 {
		v := *tp.OutputTokensPerSecond
		return "output_tps", &v
	}
	return "decode_tps", nil
}

func extractRunQuality(run core.ReportRun) (*int, *int, *float64) {
	q := run.Dashboard.Quality
	if q.Numerator == nil || q.Denominator == nil || *q.Denominator <= 0 {
		return nil, nil, nil
	}
	p, tot := int(*q.Numerator), int(*q.Denominator)
	rate := float64(p) / float64(tot)
	return &p, &tot, &rate
}

func formatRunHardwareLabel(run core.ReportRun) string {
	var parts []string
	if run.Profile.Machine.CPU != nil && strings.TrimSpace(*run.Profile.Machine.CPU) != "" {
		parts = append(parts, strings.TrimSpace(*run.Profile.Machine.CPU))
	}
	if run.Profile.Machine.MemoryTotalBytes != nil && *run.Profile.Machine.MemoryTotalBytes > 0 {
		gib := (*run.Profile.Machine.MemoryTotalBytes + (1 << 29)) / (1 << 30)
		parts = append(parts, fmt.Sprintf("%dGB", gib))
	}
	label := strings.Join(parts, " · ")
	if label == "" {
		return "Unknown Hardware"
	}
	if len(label) > 160 {
		return label[:160]
	}
	return label
}

func buildSubmissionFromReportRun(report *reportViewState, run core.ReportRun, visibility, note string) (community.SubmissionPayload, error) {
	if run.Diagnostic {
		return community.SubmissionPayload{}, fmt.Errorf("diagnostic_run_not_eligible")
	}
	runDir := resolveLocalRunDirForReport(report, run)
	manifestSHA, err := community.VerifyManifestAndHash(runDir)
	if err != nil {
		return community.SubmissionPayload{}, err
	}
	suite, bver := parseBundleLabelParts(run.Facets.BundleLabel)
	wantMajor, ok := communitySupportedSuiteMajors[suite]
	if !ok || strings.SplitN(bver, ".", 2)[0] != wantMajor {
		return community.SubmissionPayload{}, fmt.Errorf("unsupported_suite_or_bundle_version: %s@%s", suite, bver)
	}
	speedMetric, speedTPS := extractRunSpeed(run)
	passed, total, passRate := extractRunQuality(run)
	var peakMem *int64
	if run.Dashboard.SampledPeakRSSBytes != nil && *run.Dashboard.SampledPeakRSSBytes >= 0 {
		v := int64(*run.Dashboard.SampledPeakRSSBytes)
		peakMem = &v
	}
	engine := strings.TrimSpace(run.Profile.Engine.Adapter)
	if run.Profile.Engine.Family != nil && strings.TrimSpace(*run.Profile.Engine.Family) != "" {
		engine = strings.TrimSpace(*run.Profile.Engine.Family)
	}
	backend := strings.TrimSpace(run.Profile.Engine.Backend)
	if backend == "" {
		backend = "unknown"
	}
	reasoningMode := readRunReasoningMode(runDir)
	scorerVersion := readRunScorerVersion(runDir)
	artID, binding := resolveCatalogBindingForRun(run.Model)
	if visibility != "anonymous" {
		visibility = "public"
	}
	trimmedNote := truncateRunes(strings.TrimSpace(note), 280)
	hwLabel := formatRunHardwareLabel(run)
	return community.SubmissionPayload{
		SchemaVersion:        community.SubmissionSchemaVersion,
		SourceManifestSHA256: manifestSHA,
		ArtifactID:           artID,
		ModelSourceRef:       strings.TrimSpace(run.Model),
		BindingConfidence:    binding,
		Engine:               engine,
		Backend:              backend,
		Suite:                suite,
		BundleVersion:        bver,
		ScorerVersion:        scorerVersion,
		ReasoningMode:        reasoningMode,
		SpeedMetric:          speedMetric,
		SpeedTPS:             speedTPS,
		Passed:               passed,
		Total:                total,
		PassRate:             passRate,
		PeakMemBytes:         peakMem,
		HardwareLabel:        hwLabel,
		HardwareClass:        community.NormalizeHardwareClass(hwLabel),
		Visibility:           visibility,
		Note:                 trimmedNote,
	}, nil
}

func (s *viewState) syncShareStateForReport(report *reportViewState, run core.ReportRun) {
	if s.community.shareReportRef == report.reference && s.community.shareRunIndex == report.run {
		return
	}
	s.community.shareReportRef = report.reference
	s.community.shareRunIndex = report.run
	runDir := resolveLocalRunDirForReport(report, run)
	_, err := community.ManifestSHA256(runDir)
	s.community.shareEligible = !run.Diagnostic && err == nil
	s.community.shareOpen = false
	s.community.shareVisibility = "public"
	s.community.shareNote = ""
	s.community.submitting = false
	s.community.submitFeedback = ""
	s.community.submitDone = false
}

func (s *viewState) renderReportCommunityShare(c *ui.Context, report *reportViewState, run core.ReportRun) {
	s.syncShareStateForReport(report, run)
	if !s.community.shareEligible {
		return
	}
	t := tokens(c)
	ui.Column(c.Key("report-community-share")).FillWidth().Gap(t.Density.Row).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if inlineButton(c, components.ButtonSecondary, tr(c, "reports.community.share_button")).Clicked() {
				s.community.shareOpen = !s.community.shareOpen
			}
			if s.community.submitDone {
				if inlineButton(c, components.ButtonGhost, tr(c, "reports.community.open_me")).Clicked() {
					c.OpenURLThen(community.WebsiteURL()+"/me", nil)
				}
			}
		})
		if s.community.shareOpen {
			s.renderReportSharePanel(c, report, run)
		}
	})
}

func (s *viewState) renderReportSharePanel(c *ui.Context, report *reportViewState, run core.ReportRun) {
	t := tokens(c)
	status := s.ensureCommunityAuthLoaded()
	if s.community.shareVisibility == "" {
		s.community.shareVisibility = "public"
	}
	sunkenColumn(c.Key("report-share-panel"), t.Density.Stack, t.Density.Stack, t.Density.Row, func() {
		heading(c, tr(c, "reports.community.heading"), 3)
		visOpts := []components.NativeSelectOption[string]{
			{Value: "public", Label: tr(c, "reports.community.visibility_public")},
			{Value: "anonymous", Label: tr(c, "reports.community.visibility_anonymous")},
		}
		hWrapCenter(c, t.Density.Row, func() {
			secondaryCaption(c, tr(c, "reports.community.visibility_label"))
			segmentedControl(c, tr(c, "reports.community.visibility_label"), &s.community.shareVisibility, visOpts)
		})
		ui.TextInput(c.Key("report-share-note"), &s.community.shareNote).
			Placeholder(tr(c, "reports.community.note_placeholder")).
			FillWidth()
		hWrapCenter(c, t.Density.Row, func() {
			if !status.Authenticated {
				if primaryButton(c, tr(c, "reports.community.sign_in_first")).Clicked() {
					s.startCommunityGitHubSignIn(c)
				}
				return
			}
			lbl := tr(c, pick(s.community.submitting, "reports.community.submitting", "reports.community.submit"))
			btn := primaryButton(c, lbl)
			btn.Disabled(s.community.submitting)
			if !s.community.submitting && btn.Clicked() {
				s.submitOpenedReportToCommunity(c, report, run)
			}
		})
		if s.community.submitFeedback != "" {
			compactNotice(c, s.community.submitFeedbackKind, s.community.submitFeedback)
		}
	})
}

func (s *viewState) submitOpenedReportToCommunity(c *ui.Context, report *reportViewState, run core.ReportRun) {
	payload, err := buildSubmissionFromReportRun(report, run, s.community.shareVisibility, s.community.shareNote)
	if err != nil {
		s.community.submitFeedback = trf(c, "reports.community.status_failed", "error", err.Error())
		s.community.submitFeedbackKind = stateDanger
		return
	}
	s.community.submitting = true
	s.community.submitFeedback = ""
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		res, submitErr := community.SubmitPayload(ctx, payload, nil)
		s.updateViewIfActive(func() {
			s.community.submitting = false
			if submitErr != nil {
				s.community.submitFeedback = trf(c, "reports.community.status_failed", "error", submitErr.Error())
				s.community.submitFeedbackKind = stateDanger
				return
			}
			s.community.submitDone = true
			s.community.submitFeedbackKind = stateSuccess
			if res.Outcome == "duplicate" {
				s.community.submitFeedback = trf(c, "reports.community.status_duplicate", "status", res.Status)
			} else {
				s.community.submitFeedback = trf(c, "reports.community.status_created", "status", res.Status)
			}
		})
	}()
}
