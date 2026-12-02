package core

import (
	"context"
	"fmt"
	"inferyard/studio/internal/evidence"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type (
	ReportIndex     = inferyard.StudioReport
	ReportRun       = inferyard.StudioRun
	ReportSource    = inferyard.StudioSource
	ReportFacets    = inferyard.StudioFacets
	ReportProfile   = inferyard.StudioProfile
	ReportEngine    = inferyard.StudioEngine
	ReportMachine   = inferyard.StudioMachine
	ReportCounts    = inferyard.StudioCounts
	ReportQuality   = inferyard.StudioQuality
	ReportCategory  = inferyard.StudioCategory
	ReportLatency   = inferyard.StudioLatency
	ReportDashboard = inferyard.StudioDashboard
	ReportRequest   = inferyard.StudioRequest
	ReportSVGOutput = inferyard.StudioSVGOutput
)

type (
	ReportThroughput           = inferyard.StudioThroughput
	ReportOutputBlockIntervals = inferyard.StudioOutputBlockIntervals
)

func ReportListRunFromStudioRun(run ReportRun) ReportListRun {
	engine := ""
	if run.Profile.Engine.BinaryPath != nil && strings.TrimSpace(*run.Profile.Engine.BinaryPath) != "" {
		raw := strings.TrimSpace(*run.Profile.Engine.BinaryPath)
		if idx := strings.LastIndexAny(raw, `/\`); idx >= 0 && idx+1 < len(raw) {
			engine = raw[idx+1:]
		} else {
			engine = raw
		}
	}
	if engine == "" {
		engine = strings.TrimSpace(run.Profile.Engine.Adapter)
	}
	item := ReportListRun{
		RunID:        run.Source.RunID,
		Model:        run.Model,
		Engine:       engine,
		BundleLabel:  run.Facets.BundleLabel,
		Backend:      run.Profile.Engine.Backend,
		Title:        run.Profile.Title,
		Quality:      run.Dashboard.Quality,
		LatencyP50MS: run.Dashboard.Latency.P50,
		PeakRSSBytes: run.Dashboard.SampledPeakRSSBytes,
	}
	if run.Dashboard.Throughput != nil {
		item.DecodeTPS = run.Dashboard.Throughput.DecodeTokensPerSecond
		item.OutputTPS = run.Dashboard.Throughput.OutputTokensPerSecond
	}
	return item
}

func (s *Service) reportSummary(path string) (ReportSummary, error) {
	r := ReportSummary{ReportId: filepath.Base(path), Path: path, RunIds: []string{}, RunPaths: []*string{}}
	if _, e := os.Stat(path); e != nil {
		return r, e
	}
	studioPath := filepath.Join(path, "studio.json")
	file, e := os.Stat(studioPath)
	if e != nil {
		s.evictStudioReportCache(filepath.Clean(studioPath))
		r.Unreadable = true
		return r, e
	}
	r.ModifiedAt = ptr(file.ModTime().UTC().Format(time.RFC3339Nano))
	report, _, e := s.loadStudioReport(studioPath)
	if e != nil {
		r.Unreadable = true
		return r, e
	}
	for _, run := range report.Runs {
		r.RunSummaries = append(r.RunSummaries, ReportListRunFromStudioRun(run))
		r.RunIds = append(r.RunIds, run.Source.RunID)
		var p *string
		if run.Source.Path != "" {
			v := run.Source.Path
			if !filepath.IsAbs(v) {
				v = filepath.Join(path, v)
			}
			if st, e := os.Stat(filepath.Join(v, "inputs.json")); e == nil && st.Mode().IsRegular() {
				v, _ = filepath.Abs(v)
				p = &v
			}
		}
		r.RunPaths = append(r.RunPaths, p)
	}
	return r, nil
}
func (s *Service) Reports() (*string, []ReportSummary, *ApiError) {
	root := s.reportsRoot(s.userSettings())
	out := []ReportSummary{}
	if root == nil {
		return nil, out, nil
	}
	entries, e := os.ReadDir(*root)
	if os.IsNotExist(e) {
		return root, out, nil
	}
	if e != nil {
		return root, nil, Err("internal_error")
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(*root, entry.Name())
		if _, e := os.Stat(filepath.Join(path, "studio.json")); e != nil {
			continue
		}
		r, _ := s.reportSummary(path)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return str(out[i].ModifiedAt) > str(out[j].ModifiedAt) })
	return root, out, nil
}
func (s *Service) CreateReport(req CreateReportRequest) (ReportSummary, *ApiError) {
	return s.createReport(s.ctx, req)
}

func (s *Service) createReport(ctx context.Context, req CreateReportRequest) (ReportSummary, *ApiError) {
	if len(req.RunPaths) < 1 || len(req.RunPaths) > 100 {
		return ReportSummary{}, Err("invalid_request")
	}
	u := s.userSettings()
	results := s.resultsRoot(u)
	if results == nil {
		return ReportSummary{}, Conflict("settings_incomplete")
	}
	paths := []string{}
	seen := map[string]bool{}
	for _, p := range req.RunPaths {
		if !filepath.IsAbs(p) {
			return ReportSummary{}, Err("invalid_request")
		}
		p, e := Resolve(*results, p)
		if e != nil || seen[p] {
			return ReportSummary{}, Err("invalid_request")
		}
		raw, readErr := os.ReadFile(filepath.Join(p, "inputs.json"))
		if readErr == nil && evidence.IsContextSpeedRun(raw) {
			return ReportSummary{}, Err("context_speed_report_forbidden")
		}
		seen[p] = true
		paths = append(paths, p)
	}
	h, e := s.scan(u)
	if e != nil {
		return ReportSummary{}, e
	}
	known := map[string]bool{}
	for _, r := range h.StandaloneRuns {
		known[r.Path] = true
	}
	for _, b := range h.Batches {
		for _, r := range b.Runs {
			known[r.Path] = true
		}
	}
	for _, p := range paths {
		if !known[p] {
			return ReportSummary{}, Err("not_found")
		}
	}
	p := s.probe(u)
	if p.Status != "ok" {
		return ReportSummary{}, cliProbeError(p)
	}
	if apiErr := s.lockReports(ctx); apiErr != nil {
		return ReportSummary{}, apiErr
	}
	defer s.reportMu.Unlock()
	root := *s.reportsRoot(u)
	if e := os.MkdirAll(root, 0700); e != nil {
		return ReportSummary{}, Err("internal_error")
	}
	base := "report-" + time.Now().UTC().Format("20060102T150405Z")
	path := filepath.Join(root, base)
	for n := 2; ; n++ {
		_, e := os.Lstat(path)
		if os.IsNotExist(e) {
			break
		}
		if e != nil {
			return ReportSummary{}, Err("internal_error")
		}
		path = filepath.Join(root, fmt.Sprintf("%s-%d", base, n))
	}
	args := append([]string{"report", "--runs"}, paths...)
	args = append(args, "--out", path)
	out, err := s.exec(ctx, *p.Path, args...)
	if ctx.Err() != nil {
		return ReportSummary{}, Err("cancelled")
	}
	if e := exitError(out, err); e != nil {
		return ReportSummary{}, e
	}
	if out.ExitCode != 0 {
		return ReportSummary{}, Err("cli_error")
	}
	if _, e := inferyard.Parse(out.Stdout); e != nil {
		return ReportSummary{}, Err("internal_error")
	}
	r, err := s.reportSummary(path)
	if err != nil {
		return ReportSummary{}, Err("internal_error")
	}
	s.recordReportExclusivity(r.ReportId, r.RunIds)
	s.Bus.Publish("report.created", map[string]any{"report": r})
	return r, nil
}

// lockReports waits for the report lock but gives up when ctx ends.
func (s *Service) lockReports(ctx context.Context) *ApiError {
	for !s.reportMu.TryLock() {
		select {
		case <-ctx.Done():
			return Err("cancelled")
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

func (s *Service) ReportFile(relative string) (string, *ApiError) {
	root := s.reportsRoot(s.userSettings())
	if root == nil {
		return "", Err("not_found")
	}
	if relative == "" || strings.Contains(relative, "\\") || strings.ContainsRune(relative, 0) {
		return "", Err("invalid_request")
	}
	parts := strings.Split(relative, "/")
	if len(parts) < 2 {
		return "", Err("invalid_request")
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", Err("invalid_request")
		}
	}
	path, e := Resolve(filepath.Join(*root, parts[0]), filepath.Join(*root, relative))
	if e != nil {
		return "", Err("invalid_request")
	}
	if _, e = Resolve(*root, path); e != nil {
		return "", Err("invalid_request")
	}
	st, e := os.Stat(path)
	if e != nil || !st.Mode().IsRegular() {
		return "", Err("not_found")
	}
	return path, nil
}

func (s *Service) resolveReportStudioJSON(reference string) (string, *ApiError) {
	if filepath.IsAbs(reference) {
		root := s.reportsRoot(s.userSettings())
		if root == nil {
			return "", Err("not_found")
		}
		resolvedRoot, err := canonical(*root)
		if err != nil {
			return "", Err("invalid_request")
		}
		resolved, err := Resolve(resolvedRoot, reference)
		if err != nil {
			return "", Err("invalid_request")
		}
		relative, err := filepath.Rel(resolvedRoot, resolved)
		if err != nil {
			return "", Err("invalid_request")
		}
		reference = filepath.ToSlash(relative)
	}
	path, e := s.ReportFile(reference + "/studio.json")
	if e != nil {
		if e.Code == "not_found" && s.legacyReport(reference) {
			return "", &ApiError{Code: "unsupported_report_format", Message: l10n.TR("core.report.err.unsupported_format")}
		}
		return "", e
	}
	return path, nil
}

func (s *Service) ReportIndex(reference string) (*ReportIndex, *ApiError) {
	path, e := s.resolveReportStudioJSON(reference)
	if e != nil {
		return nil, e
	}
	report, _, err := s.loadStudioReport(path)
	if err != nil {
		return nil, reportUnreadable()
	}
	return &report, nil
}

func (s *Service) legacyReport(reference string) bool {
	for _, name := range []string{"index.json", "report.html"} {
		if _, e := s.ReportFile(reference + "/" + name); e == nil {
			return true
		}
	}
	return false
}

func reportUnreadable() *ApiError {
	return &ApiError{Code: "report_unreadable", Message: l10n.TR("core.report.err.unreadable")}
}
