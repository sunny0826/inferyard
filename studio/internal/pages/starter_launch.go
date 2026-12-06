package pages

import (
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"inferyard/studio/internal/core"
)

func (s *viewState) matchStarterInstalledEngine(opt starterOption) (core.EngineAsset, bool) {
	reg := s.activeRegistry()
	wantBackend := strings.ToLower(strings.TrimSpace(opt.Backend))
	modelHay := strings.ToLower(opt.ModelID + " " + opt.ModelTitle)
	requiresPrism := strings.Contains(modelHay, "ptq1_0") || strings.Contains(modelHay, "pq2_0") ||
		strings.Contains(modelHay, "ptq1") || strings.Contains(modelHay, "pq2")
	requiresQwen4 := strings.Contains(modelHay, "qwen4")

	for _, eng := range reg.Engines {
		switch opt.Engine {
		case "polystrata", "mlx-lm", "vllm", "ninfer":
			if eng.Family == opt.Engine || strings.Contains(strings.ToLower(eng.Name+" "+eng.Path), opt.Engine) {
				return eng, true
			}
			continue
		}
		isLlama := eng.Family == "llama-cpp" || (eng.Family == "" && strings.Contains(strings.ToLower(eng.Name+" "+eng.Path), "llama"))
		if !isLlama {
			continue
		}
		if requiresPrism && core.IsNonPrismLlamaEngine(eng) {
			continue
		}
		if !s.remoteView() {
			check, checked := s.checks.Engines[eng.Name]
			if checked && check.State == core.EngineCheckIneligible {
				continue
			}
			engForCheck := eng
			if checked {
				engForCheck = core.EngineWithVerifiedVersion(eng, check)
			}
			if requiresQwen4 && !core.SupportsQwen4LlamaEngine(engForCheck) {
				continue
			}
			if wantBackend != "" && wantBackend != "cpu" && checked && check.State == core.EngineCheckEligible {
				if !strings.EqualFold(strings.TrimSpace(check.Mode), wantBackend) && !check.Modes[wantBackend] {
					if strings.TrimSpace(check.Mode) != "" || len(check.Modes) > 0 {
						continue
					}
				}
			}
		}
		if wantBackend == "cuda" {
			hay := strings.ToLower(eng.Name + " " + eng.Path)
			if !strings.Contains(hay, "cuda") {
				continue
			}
		}
		return eng, true
	}
	return core.EngineAsset{}, false
}

func (s *viewState) matchStarterInstalledModel(opt starterOption) (core.ModelAsset, bool) {
	reg := s.activeRegistry()
	if opt.Engine == "polystrata" {
		fam := strings.ToLower(strings.TrimSpace(opt.Family))
		size := strings.ToLower(strings.TrimSpace(opt.Size))
		availableStrata := map[string]core.ModelAsset{}
		for _, m := range reg.Models {
			if !m.Available || m.Format != "strata_pack" {
				continue
			}
			if cleaned := cleanMatchPath(m.Path); cleaned != "" {
				availableStrata[cleaned] = m
			}
			if strataAssetMatches(strataAssetPrimaryText(m), fam, size) {
				return m, true
			}
		}
		if !s.remoteView() && len(availableStrata) > 0 {
			for _, task := range s.downloads {
				if (task.Kind != "polystrata" && task.Kind != "polystrata_model") || task.State != "done" || task.ModelConfigPath == nil {
					continue
				}
				cfgPath := cleanMatchPath(*task.ModelConfigPath)
				asset, ok := availableStrata[cfgPath]
				if !ok || (size != "" && strataAssetConflictsWithSize(asset, size)) {
					continue
				}
				if strataAssetMatches(strings.ToLower(task.DisplayName), fam, size) {
					return asset, true
				}
			}
		}
		return core.ModelAsset{}, false
	}

	if entry, ok := core.CatalogEntryByID(opt.ModelID); ok {
		if opt.ModelFormat == "directory" || opt.Engine == "mlx-lm" || opt.Engine == "vllm" {
			if u, err := url.Parse(strings.TrimSpace(entry.URL)); err == nil {
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) >= 2 {
					repoToken := normalizeMatchToken(parts[1])
					for _, m := range reg.Models {
						if m.Available && repoToken != "" && strings.Contains(normalizeMatchToken(m.Name+" "+m.Path), repoToken) {
							return m, true
						}
					}
				}
			}
		}
		if u, err := url.Parse(strings.TrimSpace(entry.URL)); err == nil {
			base := strings.ToLower(strings.TrimSpace(path.Base(u.Path)))
			if strings.HasSuffix(base, ".gguf") || strings.HasSuffix(base, ".ninfer") {
				for _, m := range reg.Models {
					if !m.Available {
						continue
					}
					if strings.EqualFold(strings.TrimSpace(m.Name), base) ||
						strings.EqualFold(filepath.Base(strings.TrimSpace(m.Path)), base) {
						return m, true
					}
				}
			}
		}
	}

	wantNorm := normalizeMatchToken(strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(starterOptionTitle(opt)), " (gguf)"), ".gguf"))
	for _, m := range reg.Models {
		if !m.Available {
			continue
		}
		mNorm := normalizeMatchToken(strings.TrimSuffix(strings.ToLower(m.Name), ".gguf"))
		if wantNorm != "" && (mNorm == wantNorm || strings.Contains(mNorm, wantNorm)) {
			return m, true
		}
	}
	return core.ModelAsset{}, false
}

func (s *viewState) findRunningStarterService(opt starterOption) (core.EngineState, bool) {
	model, ok := s.matchStarterInstalledModel(opt)
	if !ok {
		return core.EngineState{}, false
	}
	eng, hasEng := s.matchStarterInstalledEngine(opt)
	engineName := ""
	if hasEng {
		engineName = eng.Name
	}
	if svc, running := s.findRunningServiceByModelEngine(model.Name, engineName); running {
		return svc, true
	}
	return s.findRunningServiceByModelEngine(model.Name, "")
}

func (s *viewState) launchStarterOption(opt starterOption, configure bool) {
	model, hasModel := s.matchStarterInstalledModel(opt)
	eng, hasEng := s.matchStarterInstalledEngine(opt)
	if !hasModel || !hasEng {
		s.openServiceParamsDrawerForNew()
		return
	}
	ctxSize := opt.RecommendedContext
	if ctxSize <= 0 {
		ctxSize = s.recommendedStandaloneContext(model)
	}
	if ctxSize <= 0 {
		ctxSize = 8192
	}
	if model.ContextLength != nil && *model.ContextLength > 0 && ctxSize > *model.ContextLength {
		ctxSize = *model.ContextLength
	}
	extraArgs := append([]string(nil), opt.RecommendedArgs...)
	if configure {
		s.openServiceParamsDrawerForPreset(core.ServicePreset{
			Model:       model.Name,
			Engine:      eng.Name,
			ContextSize: ctxSize,
			ExtraArgs:   extraArgs,
		})
		return
	}
	s.launchOrRestartService(core.StandaloneStartRequest{
		Model:       model.Name,
		Engine:      eng.Name,
		ContextSize: ctxSize,
		ExtraArgs:   extraArgs,
	}, "")
}

func (s *viewState) matchReportRunAssets(ref string, run core.ReportRun) (nodeID string, modelName string, engineName string, ok bool) {
	targetNode := core.LocalNodeID
	if nID, _, isRemote := remoteReportReferenceParts(ref); isRemote {
		targetNode = nID
	}
	reg := s.registry
	if targetNode != core.LocalNodeID {
		node, found := s.findNode(targetNode)
		if !found || !node.Online {
			return "", "", "", false
		}
		reg = core.ProjectNodeRegistry(node)
	}
	wantModel := strings.TrimSpace(run.Model)
	if wantModel == "" {
		return "", "", "", false
	}
	wantNorm := normalizeMatchToken(wantModel)
	var matchedModel core.ModelAsset
	foundModel := false
	for _, m := range reg.Models {
		if !m.Available {
			continue
		}
		if strings.EqualFold(m.Name, wantModel) || strings.EqualFold(modelLabel(m), wantModel) ||
			(wantNorm != "" && normalizeMatchToken(m.Name) == wantNorm) {
			matchedModel = m
			foundModel = true
			break
		}
	}
	if !foundModel {
		return "", "", "", false
	}

	wantEngine := strings.TrimSpace(core.ReportEngineDisplay(run.Profile.Engine))
	wantFamily := strings.TrimSpace(emptyText(run.Profile.Engine.Family))
	wantBin := strings.TrimSpace(emptyText(run.Profile.Engine.BinaryPath))
	matchedEngine := ""
	for _, eng := range reg.Engines {
		if wantBin != "" && cleanMatchPath(eng.Path) == cleanMatchPath(wantBin) {
			matchedEngine = eng.Name
			break
		}
		if wantEngine != "" && strings.EqualFold(eng.Name, wantEngine) {
			matchedEngine = eng.Name
			break
		}
		if matchedEngine == "" && wantFamily != "" && strings.EqualFold(eng.Family, wantFamily) {
			matchedEngine = eng.Name
		}
	}
	if matchedEngine == "" && len(reg.Engines) > 0 {
		matchedEngine = reg.Engines[0].Name
	}
	if matchedEngine == "" {
		return "", "", "", false
	}
	return targetNode, matchedModel.Name, matchedEngine, true
}

func (s *viewState) canRunReportRun(ref string, run core.ReportRun) bool {
	_, _, _, ok := s.matchReportRunAssets(ref, run)
	return ok
}

func (s *viewState) openServiceParamsFromReportRun(ref string, run core.ReportRun) {
	nodeID, modelName, engineName, ok := s.matchReportRunAssets(ref, run)
	if !ok {
		return
	}
	if nodeID != "" && nodeID != s.activeNodeID() {
		s.selectViewNode(nodeID)
	}
	ctxSize := int64(8192)
	if run.ContextSize != nil && *run.ContextSize > 0 {
		ctxSize = *run.ContextSize
	}
	s.navigateTo("services", "")
	s.openServiceParamsDrawerForPreset(core.ServicePreset{
		Model:       modelName,
		Engine:      engineName,
		ContextSize: ctxSize,
	})
}
