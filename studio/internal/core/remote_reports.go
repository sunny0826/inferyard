package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	"path/filepath"
	"sort"
	"time"
)

const remoteReportRefPrefix = "remote://"

type RemoteReportImportMeta struct {
	NodeID             string    `json:"node_id"`
	NodeName           string    `json:"node_name"`
	Platform           string    `json:"platform"`
	RemoteReportID     string    `json:"remote_report_id"`
	RemoteRunIDs       []string  `json:"remote_run_ids"`
	RemoteRunPaths     []string  `json:"remote_run_paths"`
	ResumableRunPaths  *[]string `json:"resumable_run_paths,omitempty"`
	RerunnableRunPaths *[]string `json:"rerunnable_run_paths,omitempty"`
	VerifiedFromRaw    bool      `json:"verified_from_raw"`
	Exclusivity        string    `json:"exclusivity,omitempty"`
	ImportedAt         time.Time `json:"imported_at"`
}

type UnifiedReportSummary struct {
	ReportSummary
	ReportRef       string   `json:"report_ref"`
	NodeID          string   `json:"node_id"`
	NodeName        string   `json:"node_name"`
	IsRemote        bool     `json:"is_remote"`
	RemoteReportID  string   `json:"remote_report_id,omitempty"`
	VerifiedFromRaw bool     `json:"verified_from_raw"`
	Exclusivity     string   `json:"exclusivity,omitempty"`
	SourceOnline    bool     `json:"source_online"`
	CanResume       bool     `json:"can_resume"`
	CanRerun        bool     `json:"can_rerun"`
	RemoteRunPaths  []string `json:"remote_run_paths,omitempty"`
}

type remoteReportExport struct {
	Report             json.RawMessage `json:"report"`
	RemoteRunIDs       []string        `json:"remote_run_ids"`
	RemoteRunPaths     []string        `json:"remote_run_paths"`
	ResumableRunPaths  *[]string       `json:"resumable_run_paths,omitempty"`
	RerunnableRunPaths *[]string       `json:"rerunnable_run_paths,omitempty"`
	VerifiedFromRaw    bool            `json:"verified_from_raw"`
	Exclusivity        string          `json:"exclusivity,omitempty"`
}

func RemoteReportReference(nodeID, remoteReportID string) string {
	return remoteReportRefPrefix + nodeID + "/" + remoteReportID
}

func (s *Service) SyncNodeReport(ctx context.Context, nodeID, remoteReportID string) (UnifiedReportSummary, *ApiError) {
	if s.nodes == nil || !validRemoteCacheID(remoteReportID) {
		return UnifiedReportSummary{}, Err("invalid_request")
	}
	params := map[string]any{"remote_report_id": remoteReportID, "report_id": remoteReportID}
	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodReportExport, params, &raw); err != nil {
		return UnifiedReportSummary{}, err
	}
	studioRaw, envelope, err := decodeRemoteReportExport(raw)
	if err != nil {
		return UnifiedReportSummary{}, Err("report_unreadable")
	}
	report, err := inferyard.ParseStudioReport(studioRaw)
	if err != nil {
		return UnifiedReportSummary{}, Err("report_unreadable")
	}
	s.nodes.mu.RLock()
	record := s.nodes.records[nodeID]
	s.nodes.mu.RUnlock()
	meta := RemoteReportImportMeta{
		NodeID: nodeID, NodeName: record.DisplayName, Platform: record.Platform,
		RemoteReportID: remoteReportID, RemoteRunIDs: envelope.RemoteRunIDs,
		RemoteRunPaths: envelope.RemoteRunPaths, ResumableRunPaths: envelope.ResumableRunPaths,
		RerunnableRunPaths: envelope.RerunnableRunPaths, VerifiedFromRaw: envelope.VerifiedFromRaw,
		Exclusivity: envelope.Exclusivity,
		ImportedAt:  time.Now().UTC(),
	}
	if len(meta.RemoteRunIDs) == 0 {
		for _, run := range report.Runs {
			meta.RemoteRunIDs = append(meta.RemoteRunIDs, run.Source.RunID)
		}
	}
	if len(meta.RemoteRunPaths) == 0 {
		for _, run := range report.Runs {
			meta.RemoteRunPaths = append(meta.RemoteRunPaths, run.Source.Path)
		}
	}
	dir, apiErr := s.remoteReportDir(nodeID, remoteReportID, true)
	if apiErr != nil {
		return UnifiedReportSummary{}, apiErr
	}
	metaRaw, _ := json.MarshalIndent(meta, "", "  ")
	if err := writeRemoteCacheFile(dir, "studio.json", studioRaw); err != nil {
		return UnifiedReportSummary{}, Err("internal_error")
	}
	if err := writeRemoteCacheFile(dir, "import_meta.json", append(metaRaw, '\n')); err != nil {
		return UnifiedReportSummary{}, Err("internal_error")
	}
	summary := s.remoteSummary(meta, report, filepath.Join(dir, "studio.json"), meta.ImportedAt)
	s.Bus.Publish("remote_report.imported", map[string]any{"node_id": nodeID, "report": summary})
	return summary, nil
}

func (s *Service) remoteSummary(meta RemoteReportImportMeta, report ReportIndex, studioPath string, modified time.Time) UnifiedReportSummary {
	summary := ReportSummary{
		ReportId: meta.RemoteReportID, Path: filepath.Dir(studioPath),
		ModifiedAt: ptr(modified.UTC().Format(time.RFC3339Nano)),
		RunIds:     append([]string(nil), meta.RemoteRunIDs...), RunPaths: make([]*string, len(report.Runs)),
	}
	for _, run := range report.Runs {
		summary.RunSummaries = append(summary.RunSummaries, ReportListRun{
			RunID: run.Source.RunID, Model: run.Model, BundleLabel: run.Facets.BundleLabel,
			Backend: run.Profile.Engine.Backend, Title: run.Profile.Title, Quality: run.Dashboard.Quality,
		})
	}
	online := false
	nodeName := meta.NodeName
	if s.nodes != nil {
		s.nodes.mu.RLock()
		runtime := s.nodes.runtimes[meta.NodeID]
		if name := s.nodes.records[meta.NodeID].DisplayName; name != "" {
			nodeName = name
		}
		s.nodes.mu.RUnlock()
		if runtime != nil {
			runtime.mu.RLock()
			online = runtime.Online
			runtime.mu.RUnlock()
		}
	}
	canResume := online && meta.ResumableRunPaths != nil && len(*meta.ResumableRunPaths) == 1 && validRemoteRunPaths(*meta.ResumableRunPaths)
	rerunPaths := meta.RemoteRunPaths
	if meta.RerunnableRunPaths != nil {
		rerunPaths = *meta.RerunnableRunPaths
	}
	canRerun := online && validRemoteRunPaths(rerunPaths)
	return UnifiedReportSummary{
		ReportSummary: summary, ReportRef: RemoteReportReference(meta.NodeID, meta.RemoteReportID),
		NodeID: meta.NodeID, NodeName: nodeName, IsRemote: true,
		RemoteReportID: meta.RemoteReportID, VerifiedFromRaw: meta.VerifiedFromRaw,
		Exclusivity: meta.Exclusivity, SourceOnline: online, CanResume: canResume, CanRerun: canRerun,
		RemoteRunPaths: append([]string(nil), meta.RemoteRunPaths...),
	}
}

func (s *Service) AllReports() ([]UnifiedReportSummary, *ApiError) {
	_, local, apiErr := s.Reports()
	if apiErr != nil {
		return nil, apiErr
	}
	out := make([]UnifiedReportSummary, 0, len(local))
	localName := s.localNodeName()
	for _, summary := range local {
		canResume := false
		for _, path := range summary.RunPaths {
			canResume = canResume || path != nil
		}
		out = append(out, UnifiedReportSummary{
			ReportSummary: summary, ReportRef: summary.ReportId, NodeID: LocalNodeID,
			NodeName: localName, SourceOnline: true, CanResume: canResume, CanRerun: len(summary.RunIds) > 0,
		})
	}
	remoteSummaries, remoteErr := s.remoteReportSummaries("")
	if remoteErr != nil && remoteErr.Code != "settings_incomplete" {
		return nil, remoteErr
	}
	out = append(out, remoteSummaries...)
	sort.SliceStable(out, func(i, j int) bool {
		if str(out[i].ModifiedAt) != str(out[j].ModifiedAt) {
			return str(out[i].ModifiedAt) > str(out[j].ModifiedAt)
		}
		return out[i].ReportRef < out[j].ReportRef
	})
	return out, nil
}

func validRemoteRunPaths(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if !validOpaqueRemotePath(path) {
			return false
		}
	}
	return true
}

func (s *Service) ResumeRemoteReport(ctx context.Context, nodeID, remoteReportID string) ([]RunTask, *ApiError) {
	meta, apiErr := s.RemoteReportMetadata(nodeID, remoteReportID)
	if apiErr != nil {
		return nil, apiErr
	}
	if s.nodes == nil {
		return nil, Err("invalid_request")
	}
	if _, apiErr := s.nodes.peer(nodeID); apiErr != nil {
		return nil, apiErr
	}
	if meta.ResumableRunPaths == nil || len(*meta.ResumableRunPaths) != 1 || !validRemoteRunPaths(*meta.ResumableRunPaths) {
		return nil, Conflict("not_resumable")
	}
	params := map[string]any{
		"remote_report_id": remoteReportID, "remote_run_ids": meta.RemoteRunIDs,
		"from_run": (*meta.ResumableRunPaths)[0],
	}
	return s.startNodeBenchmark(ctx, nodeID, "resume", params)
}

func (s *Service) RerunRemoteReport(ctx context.Context, nodeID, remoteReportID string) ([]RunTask, *ApiError) {
	meta, apiErr := s.RemoteReportMetadata(nodeID, remoteReportID)
	if apiErr != nil {
		return nil, apiErr
	}
	if s.nodes == nil {
		return nil, Err("invalid_request")
	}
	if _, apiErr := s.nodes.peer(nodeID); apiErr != nil {
		return nil, apiErr
	}
	paths := meta.RemoteRunPaths
	if meta.RerunnableRunPaths != nil {
		paths = *meta.RerunnableRunPaths
	}
	if !validRemoteRunPaths(paths) {
		return nil, Err("invalid_request")
	}
	params := map[string]any{
		"remote_report_id": remoteReportID, "remote_run_ids": meta.RemoteRunIDs,
		"remote_run_paths": paths,
	}
	return s.startNodeBenchmark(ctx, nodeID, "rerun", params)
}
