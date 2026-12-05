//go:build ui_debug && !release

package pages

import (
	"path/filepath"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) startStrataSetup(req core.StrataSetupRequest) {
	s := p.state
	id := p.nextID("strata")
	name := "Strata"
	if v := strings.TrimSpace(req.DisplayVersion); v != "" {
		name = "Strata · " + v
	}
	outName := "strata-" + id
	outDir := filepath.Join(emptyText(s.settings.Effective.WorkspaceRoot), "engines", outName)
	task := core.DownloadTask{
		TaskId:      id,
		Kind:        core.ManagedStrataInstallMode,
		DisplayName: name,
		State:       "downloading",
		Stage:       "preflight",
		Step:        previewValue(1),
		StepTotal:   previewValue(4),
		Percent:     previewValue(10.0),
		Detail:      previewValue(l10n.TR("preview.polystrata.stage.preflight")),
		SourceUrl:   strings.TrimSpace(req.TerminalURL),
		OutName:     outName,
		OutDir:      outDir,
		StartedAt:   p.timestamp(),
	}
	s.downloads = append([]core.DownloadTask{task}, s.downloads...)
	if p.polystrataReqs == nil {
		p.polystrataReqs = map[string]core.PolystrataSetupRequest{}
	}
	p.polystrataReqs[id] = core.PolystrataSetupRequest{EngineOnly: true, DisplayVersion: name}
	p.tickPolystrataSetup(id, p.takeFailure(), 0)
	p.noticeKey = "preview.notice.polystrata_started"
}

// installStrataAsset registers a simulated managed Strata install for the preview registry.
func (p *previewSession) installStrataAsset(task *core.DownloadTask) {
	s := p.state
	instPath := emptyText(task.InstallationPath)
	engName := "Strata · " + core.StrataCatalogVersion
	for _, eng := range s.registry.Engines {
		if eng.Family == "strata" && (eng.Path == instPath || eng.Source == l10n.TR("preview.source.guided_install")) {
			engName = eng.Name
		}
	}
	s.registry.Engines = append(s.registry.Engines, core.EngineAsset{
		Name: engName, Family: "strata", Kind: "local_installation", Source: l10n.TR("preview.source.guided_install"),
		Path: instPath, Managed: true, InstallMode: core.ManagedStrataInstallMode, Version: core.StrataCatalogVersion, Deletable: true,
	})
	s.registry.DefaultEngine = engName
	if s.checks.Engines == nil {
		s.checks.Engines = map[string]core.EngineEligibility{}
	}
	s.checks.Engines[engName] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "strata", VerificationScope: "installation", Version: core.StrataCatalogVersion}
}
