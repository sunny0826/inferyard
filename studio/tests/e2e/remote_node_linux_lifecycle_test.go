package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

const (
	linuxE2EModelURL             = "https://huggingface.co/unsloth/SmolLM2-135M-Instruct-GGUF/blob/9e6855bc4be717fca1ef21360a1db4b29d5c559a/SmolLM2-135M-Instruct-Q4_K_M.gguf"
	defaultLinuxIsolatedPrefix   = "/tmp/inferyard-e2e/"
	defaultLinuxMissingCLIVer    = "0.0.99"
)

func (r *linuxRealRun) fullMode() bool {
	return strings.TrimSpace(os.Getenv("INFERYARD_LINUX_E2E_FULL")) == "1"
}

func (r *linuxRealRun) isolatedPrefix() string {
	prefix := strings.TrimSpace(os.Getenv("INFERYARD_LINUX_ISOLATED_PREFIX"))
	if prefix == "" {
		prefix = defaultLinuxIsolatedPrefix
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix
}

func (r *linuxRealRun) isIsolatedPath(p string) bool {
	cleaned := path.Clean(strings.TrimSpace(p))
	prefix := r.isolatedPrefix()
	return cleaned == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(cleaned+"/", prefix)
}

func (r *linuxRealRun) pingVersion(stage string) string {
	peer, ok := r.hub.Peer(r.nodeID)
	if !ok {
		r.fail("%s: node peer not connected", stage)
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var ping struct {
		OK         bool   `json:"ok"`
		CLIVersion string `json:"cli_version"`
	}
	if err := peer.Call(ctx, remote.MethodNodePing, struct{}{}, &ping); err != nil {
		r.fail("%s: node.ping failed: %v", stage, err)
		return ""
	}
	version := strings.TrimPrefix(strings.TrimSpace(ping.CLIVersion), "v")
	r.record(stage, map[string]any{"ok": ping.OK, "cli_version": version})
	return version
}

func (r *linuxRealRun) assertRemotePathAbsent(stage, remotePath, kind string) {
	apiErr := r.svc.DeleteNodeAsset(context.Background(), r.nodeID, remotePath, kind)
	r.record(stage, map[string]any{"path": remotePath, "error": apiErr})
	if apiErr == nil {
		r.fail("%s: path %q still existed on remote node and was deleted by probe", stage, remotePath)
		return
	}
	if !strings.Contains(apiErr.Message, "asset_delete_not_found") && apiErr.Code != "asset_delete_not_found" {
		r.fail("%s: path %q probe got %+v, want asset_delete_not_found", stage, remotePath, apiErr)
	}
}

// cancelEngineInstall starts a direct engine download, waits for live progress, cancels it,
// and confirms neither the asset registry nor the remote engines directory retains it.
func (r *linuxRealRun) cancelEngineInstall() {
	if !r.fullMode() {
		return
	}
	catalog, apiErr := r.svc.EngineCatalogForNode(r.nodeID)
	if apiErr != nil {
		r.fail("cancel probe catalog: %+v", apiErr)
		return
	}
	snap, _ := r.svc.Node(r.nodeID)
	platform := snap.Record.Platform
	var chosenFamily core.EngineFamilyCatalog
	var chosenRelease core.EngineRelease
	var chosenBuild core.EnginePlatformBuild
	for _, family := range catalog {
		if family.ID != "llama-cpp" {
			continue
		}
		for _, release := range family.Releases {
			for _, build := range release.Builds {
				if !build.CanDirectDownloadOn(platform) {
					continue
				}
				if chosenBuild.ID == "" || build.TotalBytes() > chosenBuild.TotalBytes() {
					chosenFamily, chosenRelease, chosenBuild = family, release, build
				}
			}
		}
	}
	if chosenBuild.ID == "" {
		r.fail("cancel probe: no direct_download llama-cpp build for %s", platform)
		return
	}
	const outName = "llama-cpp-cancel-probe"
	req := core.NodeDownloadStartRequest{
		Kind: "engine", Title: chosenFamily.Name + " · " + chosenRelease.Version + " (cancel probe)",
		Format: chosenFamily.ModelFormat, Source: "github", SourceURL: chosenBuild.PrimaryURL(),
		TotalBytes: chosenBuild.TotalBytes(), Family: chosenFamily.ID, ReleaseID: chosenRelease.ID,
		BuildID: chosenBuild.ID, TargetPlatform: platform, InstallMode: string(chosenBuild.AcquireMode),
		OutName: outName,
	}
	task, apiErr := r.svc.StartNodeDownload(context.Background(), r.nodeID, req)
	if apiErr != nil {
		r.fail("cancel probe StartNodeDownload: %+v", apiErr)
		return
	}
	var progress, final core.RemoteDownloadTask
	var cancelRes any
	var cancelErr *core.ApiError
	cancelled := false
	for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		snap, err := r.svc.Node(r.nodeID)
		if err != nil {
			continue
		}
		for _, dl := range snap.Downloads {
			if dl.TaskID != task.TaskID {
				continue
			}
			if !cancelled && dl.DownloadedBytes > 0 && (dl.State == "downloading" || dl.State == "preparing") {
				progress = dl
				cancelRes, cancelErr = r.svc.CancelNodeDownload(context.Background(), r.nodeID, task.TaskID)
				cancelled = true
			}
			if dl.State == "cancelled" || dl.State == "done" || dl.State == "failed" {
				final = dl
				break
			}
		}
		if final.TaskID != "" {
			break
		}
	}
	if !cancelled && final.TaskID == "" {
		cancelRes, cancelErr = r.svc.CancelNodeDownload(context.Background(), r.nodeID, task.TaskID)
	}
	r.record("engine_install_cancel", map[string]any{
		"out_name": outName, "progress": progress, "cancel": cancelRes, "cancel_error": cancelErr, "final": final,
	})
	if progress.DownloadedBytes == 0 {
		r.fail("cancel probe observed no download progress before completion (%s)", final.State)
	}
	if cancelErr != nil {
		r.fail("cancel probe CancelNodeDownload: %+v", cancelErr)
	}
	if final.State != "cancelled" {
		r.fail("cancel probe ended %s, want cancelled", final.State)
	}
	for _, eng := range r.recordAssets("assets_after_cancel").Engines {
		if strings.Contains(eng.Path, outName) || strings.Contains(eng.DeletePath, outName) {
			r.fail("cancelled engine %s still registered after cancel", outName)
		}
	}
	if modelsRoot := strings.TrimRight(strings.TrimSpace(snap.Record.ModelsRoot), "/"); modelsRoot != "" {
		enginesDir := path.Join(path.Dir(modelsRoot), "engines")
		r.assertRemotePathAbsent("cancel_disk_check_dir", path.Join(enginesDir, outName), "engine")
		r.assertRemotePathAbsent("cancel_disk_check_part", path.Join(enginesDir, outName+".part"), "engine")
	}
}

// lifecycle runs PRD §4 steps 6–10 against the paired node when INFERYARD_LINUX_E2E_FULL=1.
//   - INFERYARD_LINUX_UPGRADE_MISSING: CLI version absent from node index (default 0.0.99)
//   - INFERYARD_LINUX_UPGRADE_TARGET: CLI version the node upgrades to (required)
func (r *linuxRealRun) lifecycle() {
	if !r.fullMode() {
		return
	}
	origVersion := r.pingVersion("ping_before_lifecycle")
	model := r.downloadModel()
	engine := r.cpuEngineName()
	if model == "" || engine == "" {
		r.fail("lifecycle needs a model (%q) and a CPU llama.cpp engine (%q)", model, engine)
		return
	}
	serviceID := r.startService(model, engine)
	if serviceID == "" {
		return
	}
	r.benchmark(model, engine, serviceID)
	r.expectUpgradeError("upgrade_while_service_running", r.target(), "run_active", origVersion)
	if apiErr := r.svc.StopTargetServiceAndWait(context.Background(), r.nodeID, serviceID); apiErr != nil {
		r.fail("StopTargetServiceAndWait: %+v", apiErr)
	}
	before := r.assetDescriptors("assets_before_upgrade")
	missing := strings.TrimSpace(os.Getenv("INFERYARD_LINUX_UPGRADE_MISSING"))
	if missing == "" {
		missing = defaultLinuxMissingCLIVer
	}
	r.expectUpgradeError("upgrade_missing_version", missing, "cli_upgrade_failed", origVersion)
	r.upgrade()
	if after := r.assetDescriptors("assets_after_upgrade"); !slices.Equal(before, after) {
		r.fail("assets changed across upgrade: before=%v after=%v", before, after)
	}
	r.deleteAssets()
}

func (r *linuxRealRun) target() string { return strings.TrimSpace(os.Getenv("INFERYARD_LINUX_UPGRADE_TARGET")) }

func (r *linuxRealRun) withHubVersion(version string, fn func()) {
	previous := core.Version
	core.Version = version
	defer func() { core.Version = previous }()
	fn()
}

func (r *linuxRealRun) downloadModel() string {
	req := core.NodeDownloadStartRequest{
		Kind: "model", Title: path.Base(linuxE2EModelURL), Format: "gguf", Source: "huggingface", SourceURL: linuxE2EModelURL,
	}
	task, apiErr := r.svc.StartNodeDownload(context.Background(), r.nodeID, req)
	if apiErr != nil {
		r.fail("model download: %+v", apiErr)
		return ""
	}
	if !r.waitDownload(task.TaskID, 20*time.Minute) {
		return ""
	}
	for _, m := range r.recordAssets("assets_after_model").Models {
		if m.Available && strings.Contains(m.Name, "SmolLM2") {
			return m.Name
		}
	}
	r.fail("downloaded model missing from node models")
	return ""
}

func (r *linuxRealRun) waitDownload(taskID string, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(time.Second) {
		snap, _ := r.svc.Node(r.nodeID)
		for _, dl := range snap.Downloads {
			if dl.TaskID == taskID && (dl.State == "done" || dl.State == "failed" || dl.State == "cancelled") {
				r.record("download_"+taskID, dl)
				if dl.State != "done" {
					r.fail("download %s ended %s: %+v", taskID, dl.State, dl.Error)
				}
				return dl.State == "done"
			}
		}
	}
	_, _ = r.svc.CancelNodeDownload(context.Background(), r.nodeID, taskID)
	r.fail("download %s timed out", taskID)
	return false
}

func (r *linuxRealRun) cpuEngineName() string {
	snap, _ := r.svc.Node(r.nodeID)
	for _, e := range core.ProjectNodeRegistry(snap).Engines {
		if e.Family == "llama-cpp" && strings.HasSuffix(e.Distribution, "-cpu") {
			return e.Name
		}
	}
	return ""
}

func (r *linuxRealRun) startService(model, engine string) string {
	ctx := context.Background()
	started, apiErr := r.svc.StartTargetService(ctx, r.nodeID, core.StandaloneStartRequest{Model: model, Engine: engine, ContextSize: 4096})
	if apiErr != nil {
		r.fail("StartTargetService: %+v", apiErr)
		return ""
	}
	for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		snap, _ := r.svc.Node(r.nodeID)
		for _, st := range snap.Services {
			if st.ServiceID != started.ServiceID {
				continue
			}
			if st.State == "running" {
				logs, logErr := r.svc.TargetServiceLogs(ctx, r.nodeID, st.ServiceID, 40)
				r.record("service_running", map[string]any{"service": st, "logs": logs, "logs_error": logErr})
				if logErr != nil || strings.TrimSpace(logs) == "" {
					r.fail("service logs unavailable: %v", logErr)
				}
				return st.ServiceID
			}
			if st.State == "failed" {
				r.fail("service failed: %+v", st.Error)
				_ = r.svc.StopTargetServiceAndWait(ctx, r.nodeID, started.ServiceID)
				return ""
			}
		}
	}
	_ = r.svc.StopTargetServiceAndWait(ctx, r.nodeID, started.ServiceID)
	r.fail("service %s did not reach running", started.ServiceID)
	return ""
}

func (r *linuxRealRun) benchmark(model, engine, serviceID string) {
	task, apiErr := r.svc.StartNodeCandidateBenchmark(context.Background(), r.nodeID, core.RemoteCandidateBenchmarkRequest{
		ModelName: model, EngineName: engine, Bundles: []string{"zh-svg-pelican"}, ContextSize: 4096, ReuseServiceID: serviceID,
	})
	if apiErr != nil {
		r.fail("StartNodeCandidateBenchmark: %+v", apiErr)
		return
	}
	for deadline := time.Now().Add(30 * time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		snap, _ := r.svc.Node(r.nodeID)
		for _, job := range snap.Jobs {
			if job.Task.TaskId != task.TaskId || (job.Task.State != "done" && job.Task.State != "failed" && job.Task.State != "cancelled") {
				continue
			}
			r.record("benchmark_job", job.Task)
			if job.Task.State != "done" {
				r.fail("benchmark ended %s: %+v", job.Task.State, job.Task.Error)
				return
			}
			runID := ""
			if job.Task.RunId != nil {
				runID = strings.TrimSpace(*job.Task.RunId)
			}
			r.waitSyncedReport(strings.TrimSpace(job.RemoteReportID), runID)
			return
		}
	}
	r.fail("benchmark %s timed out", task.TaskId)
}

func (r *linuxRealRun) waitSyncedReport(reportID, runID string) {
	if reportID == "" && runID == "" {
		r.fail("benchmark completed without remote_report_id or run_id")
		return
	}
	wsPrefix := filepath.Clean(r.workspace) + string(filepath.Separator)
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		reports, _ := r.svc.AllReports()
		for _, rep := range reports {
			if !rep.IsRemote || rep.NodeID != r.nodeID {
				continue
			}
			matched := (reportID != "" && rep.RemoteReportID == reportID) || (runID != "" && slices.Contains(rep.RunIds, runID))
			if !matched {
				continue
			}
			r.record("synced_report", rep)
			if !strings.HasPrefix(filepath.Clean(rep.Path), wsPrefix) {
				r.fail("synced report path %q escaped isolated Hub workspace %q", rep.Path, r.workspace)
			}
			if !rep.VerifiedFromRaw {
				r.fail("synced report %s is not verified from raw evidence", rep.ReportId)
			}
			return
		}
	}
	r.fail("remote report (report_id=%q run_id=%q) was not synced to the Hub", reportID, runID)
}

func (r *linuxRealRun) expectUpgradeError(stage, version, code, wantVersion string) {
	r.withHubVersion(version, func() {
		_, apiErr := r.svc.UpgradeNode(context.Background(), r.nodeID)
		r.record(stage, apiErr)
		if apiErr == nil || apiErr.Code != code {
			r.fail("%s: want %s, got %+v", stage, code, apiErr)
		}
	})
	if got := r.pingVersion(stage + "_ping"); wantVersion != "" && got != wantVersion {
		r.fail("%s: ping version=%q, want unchanged %q", stage, got, wantVersion)
	}
}

func (r *linuxRealRun) upgrade() {
	target := r.target()
	if target == "" {
		r.fail("INFERYARD_LINUX_UPGRADE_TARGET is required for the upgrade stage")
		return
	}
	r.withHubVersion(target, func() {
		started := time.Now()
		record, apiErr := r.svc.UpgradeNode(context.Background(), r.nodeID)
		r.record("upgrade", map[string]any{"record": record, "error": apiErr, "seconds": int(time.Since(started).Seconds())})
		if apiErr != nil || strings.TrimPrefix(record.CLIVersion, "v") != target {
			r.fail("upgrade to %s: record=%+v err=%+v", target, record, apiErr)
		}
	})
	if got := r.pingVersion("ping_after_upgrade"); got != target {
		r.fail("post-upgrade ping version=%q, want %q", got, target)
	}
}

func (r *linuxRealRun) assetDescriptors(stage string) []string {
	reg := r.recordAssets(stage)
	var items []string
	for _, e := range reg.Engines {
		items = append(items, fmt.Sprintf("engine:%s|path=%s|delete=%s|mode=%s", e.Name, e.Path, e.DeletePath, e.InstallMode))
	}
	for _, m := range reg.Models {
		items = append(items, fmt.Sprintf("model:%s|path=%s|delete=%s|avail=%t", m.Name, m.Path, m.DeletePath, m.Available))
	}
	slices.Sort(items)
	return items
}

func (r *linuxRealRun) deleteAssets() {
	snap, err := r.svc.Node(r.nodeID)
	if err != nil {
		r.fail("deleteAssets Node: %v", err)
		return
	}
	if !r.isIsolatedPath(snap.Record.ModelsRoot) {
		r.fail("refusing full delete on non-isolated node models_root=%q (want prefix %q)", snap.Record.ModelsRoot, r.isolatedPrefix())
		return
	}
	reg := r.recordAssets("assets_before_delete")
	ctx := context.Background()
	type deletedItem struct{ path, kind string }
	var deleted []deletedItem
	for _, e := range reg.Engines {
		if !r.isIsolatedPath(e.DeletePath) {
			r.fail("refusing to delete non-isolated engine %s at %q", e.Name, e.DeletePath)
			return
		}
		if apiErr := r.svc.DeleteNodeAsset(ctx, r.nodeID, e.DeletePath, "engine"); apiErr != nil {
			r.fail("delete engine %s: %+v", e.Name, apiErr)
		} else {
			deleted = append(deleted, deletedItem{path: e.DeletePath, kind: "engine"})
		}
	}
	for _, m := range reg.Models {
		target := m.DeletePath
		if target == "" {
			target = m.Path
		}
		if !r.isIsolatedPath(target) {
			r.fail("refusing to delete non-isolated model %s at %q", m.Name, target)
			return
		}
		if apiErr := r.svc.DeleteNodeAsset(ctx, r.nodeID, target, "model"); apiErr != nil {
			r.fail("delete model %s: %+v", m.Name, apiErr)
		} else {
			deleted = append(deleted, deletedItem{path: target, kind: "model"})
		}
	}
	if left := r.recordAssets("assets_after_delete"); len(left.Engines) > 0 || len(left.Models) > 0 {
		r.fail("assets left after delete: engines=%d models=%d", len(left.Engines), len(left.Models))
	}
	for i, item := range deleted {
		r.assertRemotePathAbsent(fmt.Sprintf("delete_disk_check_%d", i), item.path, item.kind)
	}
	if afterSnap, err := r.svc.Node(r.nodeID); err == nil && len(afterSnap.Record.CachedAssetsSnapshot) > 0 {
		var assets struct {
			Roots []struct {
				Path           string `json:"path"`
				Kind           string `json:"kind"`
				DiskUsageBytes int64  `json:"disk_usage_bytes"`
			} `json:"roots"`
		}
		if json.Unmarshal(afterSnap.Record.CachedAssetsSnapshot, &assets) == nil {
			for _, root := range assets.Roots {
				if root.DiskUsageBytes != 0 {
					r.fail("root %s (%s) still reports disk_usage_bytes=%d after delete", root.Kind, root.Path, root.DiskUsageBytes)
				}
			}
		}
	}
}
