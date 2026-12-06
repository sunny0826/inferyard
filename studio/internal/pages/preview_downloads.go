//go:build ui_debug && !release

package pages

import (
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func previewTaskInRoot(outRoot string, task core.DownloadTask) bool {
	if outRoot == "" || task.OutDir == "" {
		return true
	}
	if !filepath.IsAbs(task.OutDir) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(outRoot), filepath.Clean(task.OutDir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (p *previewSession) previewOutRoot(kind string) string {
	s := p.state
	if kind == "engine" || kind == "engine_install" || kind == "polystrata" || kind == core.ManagedStrataInstallMode {
		if ws := emptyText(s.settings.Effective.WorkspaceRoot); ws != "" {
			return filepath.Join(ws, "engines")
		}
		return ""
	}
	return emptyText(s.settings.Effective.ModelsRoot)
}

func (p *previewSession) registerPreviewEngine(asset core.EngineAsset, elig core.EngineEligibility, setDefault bool) {
	s := p.state
	for _, eng := range s.registry.Engines {
		if eng.Name == asset.Name || (asset.Family != "" && eng.Family == asset.Family && asset.Path != "" && eng.Path == asset.Path) {
			if setDefault {
				s.registry.DefaultEngine = eng.Name
			}
			return
		}
	}
	s.registry.Engines = append(s.registry.Engines, asset)
	if setDefault {
		s.registry.DefaultEngine = asset.Name
	}
	if s.checks.Engines == nil {
		s.checks.Engines = map[string]core.EngineEligibility{}
	}
	s.checks.Engines[asset.Name] = elig
}

func (p *previewSession) registerPreviewModel(asset core.ModelAsset) {
	for _, m := range p.state.registry.Models {
		if asset.Path != "" && m.Path == asset.Path {
			return
		}
	}
	p.state.registry.Models = append(p.state.registry.Models, asset)
}

func (p *previewSession) startDownload(op previewDownload) {
	s := p.state
	outRoot := p.previewOutRoot(op.kind)
	if op.name == "" && op.source != "" {
		for _, task := range s.downloads {
			if task.Kind == op.kind && task.State == "downloading" && task.SourceUrl == op.source && previewTaskInRoot(outRoot, task) {
				return
			}
		}
	}
	name := op.name
	if name == "" {
		name = core.SuggestDownloadSlug(op.kind, op.source)
	}
	for base, suffix := name, 2; ; suffix++ {
		used := false
		for _, task := range s.downloads {
			used = used || (task.OutName == name && previewTaskInRoot(outRoot, task))
		}
		if !used {
			break
		}
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	id := p.nextID("download")
	u, _ := url.Parse(op.source)
	filename := path.Base(u.Path)
	if op.kind == "engine" {
		filename = "llama-server"
	}
	task := core.DownloadTask{TaskId: id, Kind: op.kind, State: "downloading", SourceUrl: op.source, OutName: name, OutDir: filepath.Join(outRoot, name), FileName: previewValue(filename), StartedAt: p.timestamp()}
	if op.kind == "engine_install" {
		task.Kind, task.DisplayName = "engine", op.family+" · "+op.version
		task.RequestedSourceUrl = op.family + ":" + op.releaseID + ":" + op.buildID
		task.Stage, task.Step, task.StepTotal, task.Percent = "preparing_uv", previewValue(1), previewValue(4), previewValue(5.0)
	}
	s.downloads = append([]core.DownloadTask{task}, s.downloads...)
	p.tickDownload(id, p.takeFailure(), 0)
	p.noticeKey = "preview.notice.download_started"
}

func (p *previewSession) hasActivePolystrataTask() bool {
	for _, task := range p.state.downloads {
		if (task.Kind == "polystrata" || task.Kind == "polystrata_model") && task.State == "downloading" {
			return true
		}
	}
	return false
}

func (p *previewSession) startPolystrataSetup(req core.PolystrataSetupRequest) {
	if p.hasActivePolystrataTask() {
		return
	}
	id := p.nextID("polystrata")
	parts := []string{"PolyStrata"}
	if req.EngineOnly {
		ver := strings.TrimSpace(req.DisplayVersion)
		if ver == "" {
			ver = "v0.2.20-poly.5"
		}
		parts = append(parts, ver)
	} else {
		for _, v := range []string{req.Family, req.Model} {
			if v = strings.TrimSpace(v); v != "" {
				parts = append(parts, v)
			}
		}
	}
	outName := "polystrata-" + id
	outDir := filepath.Join(emptyText(p.state.settings.Effective.WorkspaceRoot), "engines", outName)
	p.queueGuidedSetup(id, "polystrata", strings.Join(parts, " · "), strings.TrimSpace(req.ModelSource),
		"https://github.com/simplexai-labs/PolyStrata/archive/d62dfacbe185dfbb447e79c5fb1091ae189afc64.tar.gz", outName, outDir, req)
}

func (p *previewSession) startStrataSetup(req core.StrataSetupRequest) {
	id := p.nextID("strata")
	name := "Strata"
	if v := strings.TrimSpace(req.DisplayVersion); v != "" {
		name = "Strata · " + v
	}
	outName := "strata-" + id
	outDir := filepath.Join(emptyText(p.state.settings.Effective.WorkspaceRoot), "engines", outName)
	p.queueGuidedSetup(id, core.ManagedStrataInstallMode, name, "", strings.TrimSpace(req.TerminalURL), outName, outDir,
		core.PolystrataSetupRequest{EngineOnly: true, DisplayVersion: name})
}

func (p *previewSession) queueGuidedSetup(id, kind, displayName, modelSource, srcURL, outName, outDir string, req core.PolystrataSetupRequest) {
	task := core.DownloadTask{
		TaskId: id, Kind: kind, DisplayName: displayName, State: "downloading", Stage: "preflight",
		Step: previewValue(1), StepTotal: previewValue(4), Percent: previewValue(10.0),
		Detail: previewValue(l10n.TR("preview.polystrata.stage.preflight")), ModelSource: modelSource,
		SourceUrl: srcURL, OutName: outName, OutDir: outDir,
		LogPath: previewValue(filepath.Join(outDir, ".inferyard-setup.log")), StartedAt: p.timestamp(),
	}
	p.state.downloads = append([]core.DownloadTask{task}, p.state.downloads...)
	if p.polystrataReqs == nil {
		p.polystrataReqs = map[string]core.PolystrataSetupRequest{}
	}
	p.polystrataReqs[id] = req
	p.tickPolystrataSetup(id, p.takeFailure(), 0)
	p.noticeKey = "preview.notice.polystrata_started"
}

func (p *previewSession) tickPolystrataSetup(id string, fail bool, tick int) {
	p.after("download/"+id, 500*time.Millisecond, func() {
		for i := range p.state.downloads {
			task := &p.state.downloads[i]
			if task.TaskId != id || task.State != "downloading" {
				continue
			}
			if fail && tick == 1 {
				apiErr := core.Err("polystrata_preflight_blocked")
				apiErr.Details = map[string]any{"blockers": []map[string]any{{"code": "polystrata_xcode_clt_missing", "message": l10n.TR("preview.polystrata.blocker.xcode_clt"), "fix_command": "xcode-select --install"}}}
				task.State, task.Error, task.FinishedAt = "failed", apiErr, previewValue(p.timestamp())
				p.recordPreviewEvent("download.state", map[string]any{"task": *task})
				return
			}
			saved := p.polystrataReqs[id]
			switch tick {
			case 0:
				task.Stage, task.Step, task.Percent, task.Detail = "downloading_runtime", previewValue(2), previewValue(35.0), previewValue("PolyStrata v0.2.20-poly.5")
			case 1:
				task.Stage, task.Step, task.Percent, task.Detail = "setup_engine", previewValue(3), previewValue(65.0), previewValue(l10n.TR("preview.polystrata.stage.build_metal"))
			case 2:
				if saved.EngineOnly {
					task.Stage, task.Step, task.Percent, task.Detail = "verifying", previewValue(4), previewValue(90.0), previewValue("strata-poly")
				} else {
					task.Stage, task.Step, task.Percent, task.Detail = "downloading_model", previewValue(4), previewValue(90.0), previewValue(l10n.TR("preview.polystrata.stage.download_model"))
				}
			default:
				instPath := filepath.Join(task.OutDir, "installation.json")
				task.State, task.Stage, task.Percent, task.FinishedAt = "done", "", previewValue(100.0), previewValue(p.timestamp())
				task.EnginePath, task.InstallationPath = previewValue(instPath), previewValue(instPath)
				if !saved.EngineOnly {
					task.ModelConfigPath = previewValue(filepath.Join(task.OutDir, "strata-preview.json"))
				}
				p.installDownloadedAsset(task)
				p.recordPreviewEvent("download.state", map[string]any{"task": *task})
				return
			}
			p.tickPolystrataSetup(id, fail, tick+1)
			return
		}
	})
}

func (p *previewSession) startPolystrataModel(req core.PolystrataModelRequest) {
	if p.hasActivePolystrataTask() {
		return
	}
	fam, mod, title := strings.TrimSpace(req.Family), strings.TrimSpace(req.Model), strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.Join([]string{"PolyStrata", fam, mod}, " · ")
	}
	id := p.nextID("polystrata-model")
	modelsRoot := emptyText(p.state.settings.Effective.ModelsRoot)
	if modelsRoot == "" {
		modelsRoot = "/preview/models"
	}
	var totalBytes *int64
	if req.TotalBytes > 0 {
		totalBytes = previewValue(req.TotalBytes)
	}
	task := core.DownloadTask{
		TaskId: id, Kind: "polystrata_model", DisplayName: title, State: "downloading", Stage: "preflight",
		Step: previewValue(1), StepTotal: previewValue(3), Percent: previewValue(10.0),
		Detail: previewValue(l10n.TR("preview.polystrata.stage.preflight")), ModelSource: strings.TrimSpace(req.ModelSource),
		SourceUrl: "polystrata://" + fam + "/" + mod, OutName: "polystrata-" + strings.ToLower(fam+"-"+mod),
		OutDir: filepath.Join(modelsRoot, "polystrata-data"), TotalBytes: totalBytes, StartedAt: p.timestamp(),
	}
	p.state.downloads = append([]core.DownloadTask{task}, p.state.downloads...)
	if p.polystrataModelReqs == nil {
		p.polystrataModelReqs = map[string]core.PolystrataModelRequest{}
	}
	p.polystrataModelReqs[id] = req
	p.tickPolystrataModel(id, p.takeFailure(), 0)
	p.noticeKey = "preview.notice.polystrata_started"
}

func (p *previewSession) tickPolystrataModel(id string, fail bool, tick int) {
	p.after("download/"+id, 500*time.Millisecond, func() {
		for i := range p.state.downloads {
			task := &p.state.downloads[i]
			if task.TaskId != id || task.State != "downloading" {
				continue
			}
			if fail && tick == 1 {
				task.State, task.Error, task.FinishedAt = "failed", core.Err("polystrata_setup_failed"), previewValue(p.timestamp())
				p.recordPreviewEvent("download.state", map[string]any{"task": *task})
				return
			}
			switch tick {
			case 0:
				task.Stage, task.Step, task.Percent, task.Detail = "downloading_model", previewValue(2), previewValue(50.0), previewValue(l10n.TR("preview.polystrata.stage.download_model"))
				if task.TotalBytes != nil && *task.TotalBytes > 0 {
					task.DownloadedBytes, task.BytesPerSecond = *task.TotalBytes/2, previewValue(float64(24<<20))
				}
			case 1:
				task.Stage, task.Step, task.Percent = "verifying", previewValue(3), previewValue(92.0)
				if task.TotalBytes != nil && *task.TotalBytes > 0 {
					task.DownloadedBytes = *task.TotalBytes
				}
			default:
				req := p.polystrataModelReqs[id]
				instPath := filepath.Join(emptyText(p.state.settings.Effective.WorkspaceRoot), "engines", "polystrata-v0.2.20-poly.5", "installation.json")
				p.registerPreviewEngine(core.EngineAsset{
					Name: "PolyStrata · v0.2.20-poly.5", Family: "polystrata", Kind: "local_installation", Source: l10n.TR("preview.source.guided_install"),
					Path: instPath, Managed: true, InstallMode: "polystrata", Version: "v0.2.20-poly.5", Deletable: true,
				}, core.EngineEligibility{State: core.EngineCheckEligible, Family: "polystrata", VerificationScope: "installation", Version: "v0.2.20-poly.5"}, false)
				slug := strings.ToLower(strings.TrimSpace(req.Family) + "-" + strings.TrimSpace(req.Model))
				if slug == "-" {
					slug = "preview"
				}
				cfgPath := filepath.Join(task.OutDir, "strata-"+slug+".json")
				task.State, task.Stage, task.Percent, task.FinishedAt, task.ModelConfigPath = "done", "", previewValue(100.0), previewValue(p.timestamp()), previewValue(cfgPath)
				sizeBytes := int64(22663387424)
				if task.TotalBytes != nil && *task.TotalBytes > 0 {
					sizeBytes = *task.TotalBytes
				}
				p.registerPreviewModel(core.ModelAsset{Name: task.DisplayName, Format: "strata_pack", SizeBytes: previewValue(sizeBytes), Path: cfgPath, Available: true, Deletable: true})
				p.recordPreviewEvent("download.state", map[string]any{"task": *task})
				return
			}
			p.tickPolystrataModel(id, fail, tick+1)
			return
		}
	})
}

func (p *previewSession) tickDownload(id string, fail bool, tick int) {
	p.after("download/"+id, 600*time.Millisecond, func() {
		for i := range p.state.downloads {
			task := &p.state.downloads[i]
			if task.TaskId != id || task.State != "downloading" {
				continue
			}
			if fail && tick == 1 {
				task.State, task.Error, task.FinishedAt = "failed", core.Err("download_failed"), previewValue(p.timestamp())
				p.recordPreviewEvent("download.state", map[string]any{"task": *task})
				return
			}
			if task.Kind == "model" {
				task.DownloadedBytes += 4 << 20
				task.BytesPerSecond = previewValue(float64(4<<20) / .6)
			}
			if task.RequestedSourceUrl != "" {
				stages := []struct {
					stage string
					step  int
					pct   float64
				}{{"creating_venv", 2, 25}, {"installing_packages", 3, 50}, {"registering_engine", 4, 85}}
				if tick < len(stages) {
					task.Stage, task.Step, task.Percent = stages[tick].stage, previewValue(stages[tick].step), previewValue(stages[tick].pct)
				}
			}
			if tick < 3 {
				p.tickDownload(id, fail, tick+1)
				return
			}
			task.State, task.Stage, task.FinishedAt = "done", "", previewValue(p.timestamp())
			p.installDownloadedAsset(task)
			p.recordPreviewEvent("download.state", map[string]any{"task": *task})
			return
		}
	})
}

func (p *previewSession) installDownloadedAsset(task *core.DownloadTask) {
	if !previewTaskInRoot(p.previewOutRoot(task.Kind), *task) {
		return
	}
	guidedSource := l10n.TR("preview.source.guided_install")
	switch {
	case task.Kind == core.ManagedStrataInstallMode:
		p.registerPreviewEngine(core.EngineAsset{
			Name: "Strata · " + core.StrataCatalogVersion, Family: "strata", Kind: "local_installation", Source: guidedSource,
			Path: emptyText(task.InstallationPath), Managed: true, InstallMode: core.ManagedStrataInstallMode, Version: core.StrataCatalogVersion, Deletable: true,
		}, core.EngineEligibility{State: core.EngineCheckEligible, Family: "strata", VerificationScope: "installation", Version: core.StrataCatalogVersion}, true)
	case task.Kind == "polystrata":
		p.registerPreviewEngine(core.EngineAsset{
			Name: "PolyStrata · v0.2.20-poly.5", Family: "polystrata", Kind: "local_installation", Source: guidedSource,
			Path: emptyText(task.InstallationPath), Managed: true, InstallMode: "polystrata", Version: "v0.2.20-poly.5", Deletable: true,
		}, core.EngineEligibility{State: core.EngineCheckEligible, Family: "polystrata", VerificationScope: "installation", Version: "v0.2.20-poly.5"}, true)
		if cfgPath := emptyText(task.ModelConfigPath); cfgPath != "" {
			modelName := strings.TrimSpace(strings.TrimPrefix(task.DisplayName, "PolyStrata · "))
			if modelName == "" || modelName == task.DisplayName {
				modelName = "Qwen3.6-35B-A3B (preview)"
			}
			p.registerPreviewModel(core.ModelAsset{Name: modelName, Format: "strata_pack", SizeBytes: previewValue(int64(22663387424)), Path: cfgPath, Available: true, Deletable: true})
		}
	case task.Kind == "engine" && task.RequestedSourceUrl != "":
		instPath := filepath.Join(task.OutDir, "installation.json")
		task.EnginePath, task.InstallationPath = previewValue(instPath), previewValue(instPath)
		family, version, _ := strings.Cut(task.DisplayName, " · ")
		p.registerPreviewEngine(core.EngineAsset{
			Name: task.DisplayName, Family: family, Kind: "local_installation", Source: guidedSource,
			Path: instPath, Managed: true, InstallMode: "managed_venv", Version: version, Deletable: true,
		}, core.EngineEligibility{State: core.EngineCheckEligible, Family: family, VerificationScope: "installation", Version: version}, true)
	case task.Kind == "engine":
		name := task.OutName + " · llama-server"
		task.EnginePath = previewValue(filepath.Join(task.OutDir, "llama-server"))
		p.registerPreviewEngine(core.EngineAsset{
			Name: name, Family: "llama-cpp", Source: l10n.TR("preview.source.download"),
			Path: emptyText(task.EnginePath), Managed: true, InstallMode: "binary", Deletable: true,
		}, core.EngineEligibility{State: core.EngineCheckEligible, Version: "preview"}, true)
	default:
		name, assetPath, format := task.OutName+" · "+emptyText(task.FileName), filepath.Join(task.OutDir, emptyText(task.FileName)), "gguf"
		if strings.Contains(task.SourceUrl, "/tree/") {
			assetPath, format = task.OutDir, "directory"
		}
		task.Result = &core.DownloadResult{Bytes: task.DownloadedBytes, Sha256: strings.Repeat("0", 64)}
		p.state.registry.Models = append(p.state.registry.Models, core.ModelAsset{Name: name, Format: format, Path: assetPath, Available: true, SizeBytes: previewValue(task.DownloadedBytes)})
	}
}

func (p *previewSession) downloadLogTail(string) string {
	return "[preview] setup_engine: building strata runtime\n[preview] downloading_model: waiting for weights"
}

func previewPolystrataRequestFromTask(task core.DownloadTask, fallback core.PolystrataSetupRequest) core.PolystrataSetupRequest {
	modelSource := strings.TrimSpace(task.ModelSource)
	if modelSource == "" {
		modelSource = fallback.ModelSource
	}
	parts := strings.Split(task.DisplayName, " · ")
	if len(parts) >= 2 && strings.TrimSpace(parts[0]) == "PolyStrata" {
		req := core.PolystrataSetupRequest{Family: strings.TrimSpace(parts[1]), ModelSource: modelSource}
		if len(parts) >= 3 {
			req.Model = strings.TrimSpace(parts[2])
		}
		return req
	}
	if modelSource != "" {
		fallback.ModelSource = modelSource
	}
	return fallback
}

func previewPolystrataModelRequestFromTask(task core.DownloadTask, defaultSource string) core.PolystrataModelRequest {
	req := core.PolystrataModelRequest{Title: task.DisplayName, ModelSource: strings.TrimSpace(task.ModelSource)}
	if req.ModelSource == "" {
		req.ModelSource = defaultSource
	}
	if task.TotalBytes != nil && *task.TotalBytes > 0 {
		req.TotalBytes = *task.TotalBytes
	}
	if fam, mod, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(task.SourceUrl), "polystrata://"), "/"); ok {
		req.Family, req.Model = strings.TrimSpace(fam), strings.TrimSpace(mod)
	}
	return req
}

func (p *previewSession) cancelDownload(id string) {
	for i := range p.state.downloads {
		if task := &p.state.downloads[i]; task.TaskId == id && task.State == "downloading" {
			p.cancelEvents("download/" + id)
			task.State, task.FinishedAt, p.noticeKey = "cancelled", previewValue(p.timestamp()), "preview.notice.download_cancelled"
			return
		}
	}
}

func (p *previewSession) resolveModelURL(raw string) inferyard.ModelResolve {
	u, _ := url.Parse(raw)
	platform, host, filename := "huggingface", "huggingface.co", "model.gguf"
	if u != nil && strings.ToLower(u.Host) == "modelscope.cn" {
		platform, host = "modelscope", "modelscope.cn"
	}
	if u != nil && u.Path != "" {
		if base := path.Base(u.Path); base != "" && base != "." && base != "/" {
			filename = base
		}
	}
	rev, repo, alreadyPinned := "0123456789abcdef0123456789abcdef01234567", "preview/model", false
	var size *int64
	if entry, ok := core.CatalogEntryByURL(raw); ok {
		if entry.Revision != "" {
			rev = entry.Revision
		}
		if entry.Bytes > 0 {
			size = previewValue(entry.Bytes)
		}
		alreadyPinned = raw == entry.URL
	}
	if pinnedRev := core.PinnedSourceRevision(raw); pinnedRev != "" {
		rev, alreadyPinned = pinnedRev, true
	}
	if u != nil {
		parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
		if host == "modelscope.cn" && len(parts) >= 4 && parts[0] == "models" {
			repo = parts[1] + "/" + parts[2]
		} else if len(parts) >= 2 {
			repo = parts[0] + "/" + parts[1]
		}
	}
	if strings.Contains(raw, "/tree/") {
		pinned := "https://" + host + "/" + repo + "/tree/" + rev
		return inferyard.ModelResolve{Definition: inferyard.ModelResolveDefinition, Kind: "directory", Platform: platform, Repository: repo, Revision: rev, PinnedURL: pinned, DownloadURL: pinned, Filename: path.Base(strings.TrimSuffix(repo, "/")), Bytes: size, AlreadyPinned: alreadyPinned}
	}
	pinned := "https://" + host + "/" + repo + "/blob/" + rev + "/" + filename
	download := "https://" + host + "/" + repo + "/resolve/" + rev + "/" + filename
	if platform == "modelscope" {
		download = "https://modelscope.cn/api/v1/models/" + repo + "/repo?Revision=" + rev + "&FilePath=" + url.QueryEscape(filename)
	}
	return inferyard.ModelResolve{Definition: inferyard.ModelResolveDefinition, Platform: platform, Repository: repo, Revision: rev, Path: filename, PinnedURL: pinned, DownloadURL: download, Filename: filename, Bytes: size, AlreadyPinned: alreadyPinned}
}
