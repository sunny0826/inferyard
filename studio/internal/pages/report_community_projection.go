package pages

import (
	"path/filepath"
	"strings"

	"inferyard/internal/community"
	"inferyard/studio/internal/core"
)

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

func resolveCatalogBindingForRun(candidates []string) (string, string) {
	artID, binding, _ := community.ResolveCatalogBinding(candidates, "", "")
	return artID, binding
}

func buildSubmissionFromReportRun(report *reportViewState, run core.ReportRun, visibility, note string) (community.SubmissionPayload, error) {
	runDir := resolveLocalRunDirForReport(report, run)
	in := community.StudioRunInput{
		Diagnostic:              run.Diagnostic,
		Model:                   run.Model,
		BundleLabel:             run.Facets.BundleLabel,
		EngineAdapter:           run.Profile.Engine.Adapter,
		EngineBackend:           run.Profile.Engine.Backend,
		MachineMemoryTotalBytes: run.Profile.Machine.MemoryTotalBytes,
		QualityComplete:         run.Dashboard.Quality.Complete,
		SampledPeakRSSBytes:     run.Dashboard.SampledPeakRSSBytes,
		SampledPeakGPUBytes:     run.Dashboard.SampledPeakGPUMemoryBytes,
		LatencyP50Ms:            run.Dashboard.Latency.P50,
		LatencyP95Ms:            run.Dashboard.Latency.P95,
		ContextSize:             run.ContextSize,
	}
	if run.Profile.Engine.Family != nil {
		in.EngineFamily = *run.Profile.Engine.Family
	}
	if run.Profile.Machine.CPU != nil {
		in.MachineCPU = *run.Profile.Machine.CPU
	}
	if run.Dashboard.Throughput != nil {
		in.DecodeTokensPerSecond = run.Dashboard.Throughput.DecodeTokensPerSecond
		in.OutputTokensPerSecond = run.Dashboard.Throughput.OutputTokensPerSecond
	}
	if run.Dashboard.Quality.Numerator != nil {
		v := int64(*run.Dashboard.Quality.Numerator)
		in.QualityNumerator = &v
	}
	if run.Dashboard.Quality.Denominator != nil {
		v := int64(*run.Dashboard.Quality.Denominator)
		in.QualityDenominator = &v
	}
	for _, item := range run.SVGOutputs {
		in.SVGOutputs = append(in.SVGOutputs, community.RunSVGOutput{CaseID: item.CaseID, Status: item.Status, SVG: item.SVG})
	}
	if visibility != "anonymous" {
		visibility = "public"
	}
	return community.ProjectStudioRun(runDir, in, community.ProjectOptions{
		Visibility:   visibility,
		Note:         note,
		TruncateNote: true,
	})
}
