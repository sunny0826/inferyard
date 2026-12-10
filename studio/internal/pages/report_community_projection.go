package pages

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"inferyard/studio/internal/catalog"
	"inferyard/studio/internal/community"
	"inferyard/studio/internal/core"
)

var communitySupportedSuiteMajors = map[string]string{
	"zh-core":          "3",
	"zh-svg-pelican":   "1",
	"zh-context-speed": "2026",
	"zh-smoke":         "3",
}

var communitySuiteAliases = map[string]string{
	"zh-core-v3":            "zh-core",
	"zh-smoke-v3":           "zh-smoke",
	"zh-svg-pelican-v1":     "zh-svg-pelican",
	"zh-context-speed-2026": "zh-context-speed",
}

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

func normalizeCommunitySuite(raw string) string {
	key := strings.TrimSpace(raw)
	if mapped, ok := communitySuiteAliases[key]; ok {
		return mapped
	}
	return key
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

type frozenRunInputs struct {
	Documents struct {
		Run struct {
			Payload struct {
				DefinitionVersions struct {
					Scoring string `json:"scoring"`
				} `json:"definition_versions"`
			} `json:"payload"`
		} `json:"run"`
		Config struct {
			Payload struct {
				Generation struct {
					ReasoningMode string `json:"reasoning_mode"`
				} `json:"generation"`
				Model struct {
					ArtifactID  string `json:"artifact_id"`
					LocalPath   string `json:"local_path"`
					Path        string `json:"path"`
					Repo        string `json:"repo"`
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"payload"`
		} `json:"config"`
	} `json:"documents"`
	Config struct {
		Generation struct {
			ReasoningMode string `json:"reasoning_mode"`
		} `json:"generation"`
		Model struct {
			ArtifactID  string `json:"artifact_id"`
			LocalPath   string `json:"local_path"`
			Path        string `json:"path"`
			Repo        string `json:"repo"`
			DisplayName string `json:"display_name"`
		} `json:"model"`
	} `json:"config"`
}

func readFrozenInputs(runDir string) *frozenRunInputs {
	raw, err := os.ReadFile(filepath.Join(runDir, "inputs.json"))
	if err != nil {
		return nil
	}
	var inp frozenRunInputs
	if json.Unmarshal(raw, &inp) != nil {
		return nil
	}
	return &inp
}

func collectModelCandidates(runDir, runModel string) []string {
	var raw []string
	if inp := readFrozenInputs(runDir); inp != nil {
		m := inp.Documents.Config.Payload.Model
		if m.ArtifactID == "" && m.LocalPath == "" && m.Path == "" && m.Repo == "" {
			m = inp.Config.Model
		}
		raw = append(raw, m.ArtifactID, m.LocalPath, m.Path, m.Repo, runModel, m.DisplayName)
	} else {
		raw = append(raw, runModel)
	}
	var out []string
	for _, s := range raw {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func portableBase(raw string) string {
	norm := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"), "/")
	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 {
		return norm[idx+1:]
	}
	return norm
}

func safeModelSourceRef(candidates []string) string {
	for _, c := range candidates {
		if strings.EqualFold(c, "local") {
			continue
		}
		ref := c
		if strings.ContainsAny(ref, `/\`) {
			ref = portableBase(ref)
		}
		if len(ref) > 320 {
			return ref[:320]
		}
		return ref
	}
	return "local-model"
}

func indexArtifactSources(art catalog.RawArtifact, byBase map[string]string, ambiguous map[string]bool) {
	for _, src := range []*catalog.RawSource{art.Sources.HF, art.Sources.ModelScope} {
		if src == nil || src.Path == "" {
			continue
		}
		key := strings.ToLower(portableBase(src.Path))
		if prev, exists := byBase[key]; !exists {
			byBase[key] = art.ID
		} else if prev != art.ID {
			ambiguous[key] = true
		}
	}
}

func buildUniqueBasenameIndex(doc *catalog.RawCatalog) (map[string]bool, map[string]string) {
	known := map[string]bool{}
	byBase := map[string]string{}
	ambiguous := map[string]bool{}
	for _, fam := range doc.Models {
		for _, art := range fam.Artifacts {
			known[art.ID] = true
			indexArtifactSources(art, byBase, ambiguous)
		}
	}
	for k := range ambiguous {
		delete(byBase, k)
	}
	return known, byBase
}

func resolveCatalogBindingForRun(candidates []string) (string, string) {
	doc, _, _, err := catalog.LoadBestCatalog()
	if err == nil && doc != nil {
		known, byBase := buildUniqueBasenameIndex(doc)
		for _, cand := range candidates {
			if strings.EqualFold(cand, "local") {
				continue
			}
			if known[cand] {
				return cand, "catalog_matched"
			}
			if aid, ok := byBase[strings.ToLower(portableBase(cand))]; ok {
				return aid, "catalog_matched"
			}
		}
	}
	ref := safeModelSourceRef(candidates)
	base := strings.TrimSuffix(portableBase(ref), filepath.Ext(portableBase(ref)))
	if base == "" || base == "." {
		base = "local-model"
	}
	if len(base) > 160 {
		base = base[:160]
	}
	return base, "unmatched_local"
}

func readRunReasoningMode(runDir string) string {
	if inp := readFrozenInputs(runDir); inp != nil {
		for _, cand := range []string{inp.Documents.Config.Payload.Generation.ReasoningMode, inp.Config.Generation.ReasoningMode} {
			if m := strings.ToLower(strings.TrimSpace(cand)); m == "on" || m == "off" {
				return m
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

func scorerVersionFromEvents(runDir string) string {
	raw, err := os.ReadFile(filepath.Join(runDir, "events.jsonl"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, `"score"`) && !strings.Contains(line, `"request_scored"`) {
			continue
		}
		var ev struct {
			EventType string `json:"event_type"`
			Data      struct {
				ScorerVersion string `json:"scorer_version"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && (ev.EventType == "score" || ev.EventType == "request_scored") {
			if v := strings.TrimSpace(ev.Data.ScorerVersion); v != "" {
				return v
			}
		}
	}
	return ""
}

func readRunScorerVersion(runDir string) string {
	if inp := readFrozenInputs(runDir); inp != nil {
		if v := strings.TrimSpace(inp.Documents.Run.Payload.DefinitionVersions.Scoring); v != "" {
			return v
		}
	}
	if v := scorerVersionFromEvents(runDir); v != "" {
		return v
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

func truncateUTF16(s string, maxUnits int) string {
	var out strings.Builder
	units := 0
	for _, r := range s {
		n := len(utf16.Encode([]rune{r}))
		if units+n > maxUnits {
			break
		}
		out.WriteRune(r)
		units += n
	}
	return out.String()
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
	if !q.Complete || q.Numerator == nil || q.Denominator == nil || *q.Denominator <= 0 {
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
	rawSuite, bver := parseBundleLabelParts(run.Facets.BundleLabel)
	suite := normalizeCommunitySuite(rawSuite)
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
	candidates := collectModelCandidates(runDir, run.Model)
	artID, binding := resolveCatalogBindingForRun(candidates)
	if visibility != "anonymous" {
		visibility = "public"
	}
	hwLabel := formatRunHardwareLabel(run)
	return community.SubmissionPayload{
		SchemaVersion:        community.SubmissionSchemaVersion,
		SourceManifestSHA256: manifestSHA,
		ArtifactID:           artID,
		ModelSourceRef:       safeModelSourceRef(candidates),
		BindingConfidence:    binding,
		Engine:               engine,
		Backend:              backend,
		Suite:                suite,
		BundleVersion:        bver,
		ScorerVersion:        readRunScorerVersion(runDir),
		ReasoningMode:        readRunReasoningMode(runDir),
		SpeedMetric:          speedMetric,
		SpeedTPS:             speedTPS,
		Passed:               passed,
		Total:                total,
		PassRate:             passRate,
		PeakMemBytes:         peakMem,
		HardwareLabel:        hwLabel,
		HardwareClass:        community.NormalizeHardwareClass(hwLabel),
		Visibility:           visibility,
		Note:                 truncateUTF16(strings.TrimSpace(note), 280),
	}, nil
}
