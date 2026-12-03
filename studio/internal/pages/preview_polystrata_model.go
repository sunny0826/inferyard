//go:build ui_debug && !release

package pages

import (
	"path/filepath"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) startPolystrataModel(req core.PolystrataModelRequest) {
	s := p.state
	for _, task := range s.downloads {
		if (task.Kind == "polystrata" || task.Kind == "polystrata_model") && task.State == "downloading" {
			return
		}
	}
	fam := strings.TrimSpace(req.Family)
	mod := strings.TrimSpace(req.Model)
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.Join([]string{"PolyStrata", fam, mod}, " · ")
	}
	id := p.nextID("polystrata-model")
	modelsRoot := emptyText(s.settings.Effective.ModelsRoot)
	if modelsRoot == "" {
		modelsRoot = "/preview/models"
	}
	dataDir := filepath.Join(modelsRoot, "polystrata-data")
	var totalBytes *int64
	if req.TotalBytes > 0 {
		totalBytes = previewValue(req.TotalBytes)
	}
	task := core.DownloadTask{
		TaskId:      id,
		Kind:        "polystrata_model",
		DisplayName: title,
		State:       "downloading",
		Stage:       "preflight",
		Step:        previewValue(1),
		StepTotal:   previewValue(3),
		Percent:     previewValue(10.0),
		Detail:      previewValue(l10n.TR("preview.polystrata.stage.preflight")),
		ModelSource: strings.TrimSpace(req.ModelSource),
		SourceUrl:   "polystrata://" + fam + "/" + mod,
		OutName:     "polystrata-" + strings.ToLower(fam+"-"+mod),
		OutDir:      dataDir,
		TotalBytes:  totalBytes,
		StartedAt:   p.timestamp(),
	}
	s.downloads = append([]core.DownloadTask{task}, s.downloads...)
	if p.polystrataModelReqs == nil {
		p.polystrataModelReqs = map[string]core.PolystrataModelRequest{}
	}
	p.polystrataModelReqs[id] = req
	p.tickPolystrataModel(id, p.takeFailure(), 0)
	p.noticeKey = "preview.notice.polystrata_started"
}

func (p *previewSession) tickPolystrataModel(id string, fail bool, tick int) {
	p.after("download/"+id, 500*time.Millisecond, func() {
		s := p.state
		for i := range s.downloads {
			task := &s.downloads[i]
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
				task.Stage, task.Step, task.Percent = "downloading_model", previewValue(2), previewValue(50.0)
				task.Detail = previewValue(l10n.TR("preview.polystrata.stage.download_model"))
				if task.TotalBytes != nil && *task.TotalBytes > 0 {
					task.DownloadedBytes = *task.TotalBytes / 2
					task.BytesPerSecond = previewValue(float64(24 << 20))
				}
			case 1:
				task.Stage, task.Step, task.Percent = "verifying", previewValue(3), previewValue(92.0)
				if task.TotalBytes != nil && *task.TotalBytes > 0 {
					task.DownloadedBytes = *task.TotalBytes
				}
			default:
				req := p.polystrataModelReqs[id]
				p.ensurePreviewPolystrataEngine()
				slug := strings.ToLower(strings.TrimSpace(req.Family) + "-" + strings.TrimSpace(req.Model))
				if slug == "-" {
					slug = "preview"
				}
				cfgPath := filepath.Join(task.OutDir, "strata-"+slug+".json")
				task.State, task.Stage, task.Percent, task.FinishedAt = "done", "", previewValue(100.0), previewValue(p.timestamp())
				task.ModelConfigPath = previewValue(cfgPath)
				sizeBytes := int64(22663387424)
				if task.TotalBytes != nil && *task.TotalBytes > 0 {
					sizeBytes = *task.TotalBytes
				}
				exists := false
				for _, m := range s.registry.Models {
					if m.Path == cfgPath {
						exists = true
						break
					}
				}
				if !exists {
					s.registry.Models = append(s.registry.Models, core.ModelAsset{
						Name:      task.DisplayName,
						Format:    "strata_pack",
						SizeBytes: previewValue(sizeBytes),
						Path:      cfgPath,
						Available: true,
						Deletable: true,
					})
				}
				p.recordPreviewEvent("download.state", map[string]any{"task": *task})
				return
			}
			p.tickPolystrataModel(id, fail, tick+1)
			return
		}
	})
}

func (p *previewSession) ensurePreviewPolystrataEngine() {
	s := p.state
	for _, eng := range s.registry.Engines {
		if eng.Family == "polystrata" {
			return
		}
	}
	engName := "PolyStrata · v0.2.20-poly.5"
	instPath := filepath.Join(emptyText(s.settings.Effective.WorkspaceRoot), "engines", "polystrata-v0.2.20-poly.5", "installation.json")
	s.registry.Engines = append(s.registry.Engines, core.EngineAsset{
		Name: engName, Family: "polystrata", Kind: "local_installation", Source: l10n.TR("preview.source.guided_install"),
		Path: instPath, Managed: true, InstallMode: "polystrata", Version: "v0.2.20-poly.5", Deletable: true,
	})
	if s.checks.Engines == nil {
		s.checks.Engines = map[string]core.EngineEligibility{}
	}
	s.checks.Engines[engName] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "polystrata", VerificationScope: "installation", Version: "v0.2.20-poly.5"}
}

func previewPolystrataModelRequestFromTask(task core.DownloadTask, defaultSource string) core.PolystrataModelRequest {
	req := core.PolystrataModelRequest{
		Title:       task.DisplayName,
		ModelSource: strings.TrimSpace(task.ModelSource),
	}
	if req.ModelSource == "" {
		req.ModelSource = defaultSource
	}
	if task.TotalBytes != nil && *task.TotalBytes > 0 {
		req.TotalBytes = *task.TotalBytes
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(task.SourceUrl), "polystrata://")
	if fam, mod, ok := strings.Cut(trimmed, "/"); ok {
		req.Family = strings.TrimSpace(fam)
		req.Model = strings.TrimSpace(mod)
	}
	return req
}
