//go:build ui_debug && !release

package pages

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) startNodeDownload(_ context.Context, nodeID string, req core.NodeDownloadStartRequest) (core.RemoteDownloadTask, *core.ApiError) {
	node := p.state.previewNodeSnapshot(nodeID)
	if node == nil || !node.Online {
		return core.RemoteDownloadTask{}, core.Err("node_offline")
	}
	task := core.RemoteDownloadTask{
		TaskID: p.nextID("remote-dl"), Title: req.Title, Kind: req.Kind, Format: req.Format, Source: req.Source, SourceURL: req.SourceURL,
		State: "downloading", TotalBytes: req.TotalBytes, BytesPerSecond: 72.5 * 1048576, StartedAt: p.timestamp(),
	}
	if task.TotalBytes <= 0 {
		task.TotalBytes = 128 << 20
	}
	if p.takeFailure() {
		task.State, task.Error, task.FinishedAt = "failed", core.Err("remote_rpc_failed"), previewValue(p.timestamp())
	} else {
		p.scheduleRemoteDownloadTick(nodeID, task.TaskID)
	}
	node.Downloads = append(node.Downloads, task)
	return task, nil
}

func (p *previewSession) cancelNodeDownload(_ context.Context, nodeID, taskID string) (core.RemoteDownloadTask, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.RemoteDownloadTask{}, err
	}
	for i := range node.Downloads {
		task := &node.Downloads[i]
		if task.TaskID == taskID {
			task.State, task.BytesPerSecond, task.FinishedAt = "cancelled", 0, previewValue(p.timestamp())
			p.cancelEvents("node-download-" + taskID)
			return *task, nil
		}
	}
	return core.RemoteDownloadTask{}, core.Err("not_found")
}

func (p *previewSession) scheduleRemoteDownloadTick(nodeID, taskID string) {
	p.after("node-download-"+taskID, 700*time.Millisecond, func() {
		node := p.state.previewNodeSnapshot(nodeID)
		if node == nil {
			return
		}
		for i := range node.Downloads {
			task := &node.Downloads[i]
			if task.TaskID != taskID || task.State != "downloading" {
				continue
			}
			step := max(int64(512<<20), task.TotalBytes/5)
			task.DownloadedBytes = min(task.TotalBytes, task.DownloadedBytes+step)
			if task.DownloadedBytes < task.TotalBytes {
				p.scheduleRemoteDownloadTick(nodeID, taskID)
				return
			}
			p.completeNodeDownload(node, task)
			return
		}
	})
}

func (p *previewSession) completeNodeDownload(node *core.NodeSnapshot, task *core.RemoteDownloadTask) {
	task.State, task.BytesPerSecond, task.FinishedAt = "done", 0, previewValue(p.timestamp())
	scan := nodeAssetScan(*node)
	if task.Kind == "engine" {
		root := path.Dir(strings.ReplaceAll(node.Record.ModelsRoot, `\`, "/"))
		if nodeUsesWindowsPaths(*node) {
			root = strings.ReplaceAll(root, "/", `\`)
		}
		req := p.state.nodes.downloadRequests[node.Record.NodeID][task.TaskID]
		dirName := req.OutName
		if dirName == "" {
			dirName = req.BuildID
		}
		if dirName == "" {
			dirName = sanitizeRemoteOutName(task.Title)
		}
		exeName := "llama-server"
		if nodeUsesWindowsPaths(*node) {
			exeName = "llama-server.exe"
		}
		engineDir := previewRemoteAssetPath(node, previewRemoteAssetPath(node, root, "engines"), dirName)
		task.OutPath = previewRemoteAssetPath(node, engineDir, exeName)
		if req.Upgrade && req.ReplacePath != "" {
			scan.Engines = slices.DeleteFunc(scan.Engines, func(e inferyard.ScannedEngine) bool { return e.Path == req.ReplacePath })
		}
		scan.Engines = append(scan.Engines, inferyard.ScannedEngine{
			Path: task.OutPath, Family: req.Family, Version: req.ReleaseID, Distribution: req.BuildID,
			InstallMode: "binary", Managed: previewValue(true), Deletable: previewValue(true),
		})
		if st, ok := p.state.nodes.engineUpdates[node.Record.NodeID]; ok {
			for k, u := range st.Updates {
				if strings.EqualFold(u.Family, req.Family) && u.LatestVersion == req.ReleaseID {
					delete(st.Updates, k)
					st.UpdatableCount = max(0, st.UpdatableCount-1)
				}
			}
			p.state.nodes.engineUpdates[node.Record.NodeID] = st
		}
	} else {
		format := "directory"
		name := task.Title
		if task.Format == "gguf" {
			format = "gguf"
			if sourceName := remoteModelURLTitle(task.SourceURL); strings.HasSuffix(strings.ToLower(sourceName), ".gguf") {
				name = sourceName
			} else if !strings.HasSuffix(strings.ToLower(name), ".gguf") {
				name += ".gguf"
			}
		}
		task.OutPath = previewRemoteAssetPath(node, node.Record.ModelsRoot, name)
		scan.Models = append(scan.Models, inferyard.ScannedModel{
			Name: name, Path: task.OutPath, Format: format, Available: true, SizeBytes: previewValue(task.TotalBytes),
		})
		updatePreviewNodeStorage(&scan, node.Record.ModelsRoot, task.TotalBytes)
	}
	updatePreviewAssetSnapshot(node, scan)
	p.state.enqueueStatusToast(l10n.TRf("nodes.lib.toast.dl_done", "node", nodeDisplayName(*node), "name", task.Title))
}

func updatePreviewNodeStorage(scan *inferyard.AssetScan, rootPath string, delta int64) {
	if scan.TotalModelBytes != nil {
		scan.TotalModelBytes = previewValue(max(0, *scan.TotalModelBytes+delta))
	}
	for i := range scan.Roots {
		root := &scan.Roots[i]
		if root.Kind == "models" && root.Path == rootPath {
			root.DiskUsageBytes = max(0, root.DiskUsageBytes+delta)
			if root.DiskFreeBytes != nil {
				root.DiskFreeBytes = previewValue(max(0, *root.DiskFreeBytes-delta))
			}
		}
	}
}

func (p *previewSession) deleteNodeAsset(_ context.Context, nodeID, target, kind string) *core.ApiError {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return err
	}
	scan := nodeAssetScan(*node)
	if kind == "engine" {
		scan.Engines = slices.DeleteFunc(scan.Engines, func(engine inferyard.ScannedEngine) bool { return engine.Path == target })
	} else {
		scan.Models = slices.DeleteFunc(scan.Models, func(model inferyard.ScannedModel) bool {
			if model.Path != target {
				return false
			}
			if model.SizeBytes != nil {
				updatePreviewNodeStorage(&scan, node.Record.ModelsRoot, -*model.SizeBytes)
			}
			return true
		})
	}
	updatePreviewAssetSnapshot(node, scan)
	return nil
}

func (p *previewSession) updateNodeEngine(ctx context.Context, nodeID, engName string) (core.RemoteDownloadTask, *core.ApiError) {
	node, err := p.previewOnlineNode(nodeID)
	if err != nil {
		return core.RemoteDownloadTask{}, err
	}
	upd, ok := p.state.nodes.engineUpdates[nodeID].Updates[engName]
	if !ok || !upd.HasUpdate {
		return core.RemoteDownloadTask{}, core.Err("not_found")
	}
	var replacePath string
	for _, eng := range core.ProjectNodeRegistry(*node).Engines {
		if eng.Name == engName {
			replacePath = eng.Path
			break
		}
	}
	req := core.NodeDownloadStartRequest{
		Kind: "engine", Title: upd.Family + " " + upd.LatestVersion, Source: upd.Source, SourceURL: upd.DownloadURL,
		Family: upd.Family, ReleaseID: upd.LatestVersion, BuildID: upd.Distribution,
		OutName: upd.Family + "-" + upd.Distribution, TotalBytes: 128 << 20, Upgrade: true, ReplacePath: replacePath,
	}
	task, err := p.startNodeDownload(ctx, nodeID, req)
	if err == nil {
		if p.state.nodes.downloadRequests == nil {
			p.state.nodes.downloadRequests = map[string]map[string]core.NodeDownloadStartRequest{}
		}
		if p.state.nodes.downloadRequests[nodeID] == nil {
			p.state.nodes.downloadRequests[nodeID] = map[string]core.NodeDownloadStartRequest{}
		}
		p.state.nodes.downloadRequests[nodeID][task.TaskID] = req
	}
	return task, err
}
