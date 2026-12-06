package pages

import (
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"inferyard/studio/internal/core"
)

func normalizeMatchToken(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func strataAssetPrimaryText(asset core.ModelAsset) string {
	if len(asset.CoveredPaths) > 0 {
		return strings.ToLower(asset.Name + " " + strings.Join(asset.CoveredPaths, " "))
	}
	return strings.ToLower(asset.Name + " " + asset.Path)
}

func strataAssetMatches(hay, fam, size string) bool {
	if fam == "" || size == "" {
		return false
	}
	if strings.Contains(hay, fam) && strings.Contains(hay, size) {
		return true
	}
	normHay, normFam, normSize := normalizeMatchToken(hay), normalizeMatchToken(fam), normalizeMatchToken(size)
	return normFam != "" && normSize != "" && strings.Contains(normHay, normFam) && strings.Contains(normHay, normSize)
}

var polystrataKnownQuantSizes = []string{
	"ud-q4_k_m", "ud-q3_k_m", "ud-q2_k_xl", "ud-q3_k_xl", "ud-q4_k_xl",
	"iq1_m", "q2_0", "iq3_xxs", "iq3_s",
}

func strataAssetConflictsWithSize(asset core.ModelAsset, wantSize string) bool {
	hay := strataAssetPrimaryText(asset)
	normHay, normWant := normalizeMatchToken(hay), normalizeMatchToken(wantSize)
	if strings.Contains(hay, wantSize) || (normWant != "" && strings.Contains(normHay, normWant)) {
		return false
	}
	for _, other := range polystrataKnownQuantSizes {
		normOther := normalizeMatchToken(other)
		if other != wantSize && (strings.Contains(hay, other) || (normOther != "" && strings.Contains(normHay, normOther))) {
			return true
		}
	}
	return false
}

func (s *viewState) matchStarterEngineIn(reg core.Registry, opt starterOption, checkLocal, matchNamePath bool) (core.EngineAsset, bool) {
	wantBackend := strings.ToLower(strings.TrimSpace(opt.Backend))
	modelHay := strings.ToLower(opt.ModelID + " " + opt.ModelTitle)
	requiresPrism := strings.Contains(modelHay, "ptq1_0") || strings.Contains(modelHay, "pq2_0") ||
		strings.Contains(modelHay, "ptq1") || strings.Contains(modelHay, "pq2")
	requiresQwen4 := strings.Contains(modelHay, "qwen4")

	for _, eng := range reg.Engines {
		switch opt.Engine {
		case "polystrata", "mlx-lm", "vllm", "ninfer":
			if eng.Family == opt.Engine || (matchNamePath && strings.Contains(strings.ToLower(eng.Name+" "+eng.Path), opt.Engine)) {
				return eng, true
			}
			continue
		}
		nameHay := strings.ToLower(eng.Name)
		if matchNamePath {
			nameHay = strings.ToLower(eng.Name + " " + eng.Path)
		}
		if eng.Family != "llama-cpp" && !(eng.Family == "" && strings.Contains(nameHay, "llama")) {
			continue
		}
		if requiresPrism && core.IsNonPrismLlamaEngine(eng) {
			continue
		}
		if checkLocal {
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
			if wantBackend == "" || wantBackend == "cpu" {
				return eng, true
			}
			if checked && check.State == core.EngineCheckEligible {
				if strings.EqualFold(strings.TrimSpace(check.Mode), wantBackend) || check.Modes[wantBackend] {
					return eng, true
				}
				if strings.TrimSpace(check.Mode) != "" || len(check.Modes) > 0 {
					continue
				}
			}
		}
		if wantBackend == "cuda" && !strings.Contains(strings.ToLower(eng.Name+" "+eng.Path), "cuda") {
			continue
		}
		return eng, true
	}
	return core.EngineAsset{}, false
}

func (s *viewState) matchStarterInstalledEngine(opt starterOption) (core.EngineAsset, bool) {
	return s.matchStarterEngineIn(s.activeRegistry(), opt, !s.remoteView(), true)
}

func (s *viewState) isStarterEngineInstalled(opt starterOption) bool {
	_, ok := s.matchStarterEngineIn(s.registry, opt, true, false)
	return ok
}

func (s *viewState) matchStarterModelIn(reg core.Registry, opt starterOption, checkDownloads, allowFuzzyTitle bool) (core.ModelAsset, bool) {
	if opt.Engine == "polystrata" {
		fam := strings.ToLower(strings.TrimSpace(emptyText(opt.Family)))
		size := strings.ToLower(strings.TrimSpace(emptyText(opt.Size)))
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
		if !checkDownloads || len(availableStrata) == 0 {
			return core.ModelAsset{}, false
		}
		seenCfg := map[string]bool{}
		for _, task := range s.downloads {
			if (task.Kind != "polystrata" && task.Kind != "polystrata_model") || task.State != "done" || task.ModelConfigPath == nil {
				continue
			}
			cfgPath := cleanMatchPath(*task.ModelConfigPath)
			if cfgPath == "" || seenCfg[cfgPath] {
				continue
			}
			seenCfg[cfgPath] = true
			asset, ok := availableStrata[cfgPath]
			if !ok || (size != "" && strataAssetConflictsWithSize(asset, size)) {
				continue
			}
			if strataAssetMatches(strings.ToLower(task.DisplayName), fam, size) {
				return asset, true
			}
		}
		return core.ModelAsset{}, false
	}

	if entry, ok := core.CatalogEntryByID(opt.ModelID); ok {
		if opt.ModelFormat == "directory" || opt.Engine == "mlx-lm" || opt.Engine == "vllm" {
			if u, err := url.Parse(strings.TrimSpace(entry.URL)); err == nil {
				if parts := strings.Split(strings.Trim(u.Path, "/"), "/"); len(parts) >= 2 {
					repoToken := normalizeMatchToken(parts[1])
					for _, m := range reg.Models {
						if m.Available && repoToken != "" && strings.Contains(normalizeMatchToken(m.Name+" "+m.Path), repoToken) {
							return m, true
						}
					}
				}
			}
			if !allowFuzzyTitle {
				return core.ModelAsset{}, false
			}
		}
		if u, err := url.Parse(strings.TrimSpace(entry.URL)); err == nil {
			base := strings.ToLower(strings.TrimSpace(path.Base(u.Path)))
			if strings.HasSuffix(base, ".gguf") || strings.HasSuffix(base, ".ninfer") {
				for _, m := range reg.Models {
					if m.Available && (strings.EqualFold(strings.TrimSpace(m.Name), base) || strings.EqualFold(filepath.Base(strings.TrimSpace(m.Path)), base)) {
						return m, true
					}
				}
			}
		}
	}
	if !allowFuzzyTitle {
		return core.ModelAsset{}, false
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

func (s *viewState) matchStarterInstalledModel(opt starterOption) (core.ModelAsset, bool) {
	return s.matchStarterModelIn(s.activeRegistry(), opt, !s.remoteView(), true)
}

func (s *viewState) hasStarterModelInstalled(opt starterOption) bool {
	if opt.Engine != "polystrata" {
		if entry, ok := core.CatalogEntryByID(opt.ModelID); ok && s.isModelEntryDownloaded(entry) {
			return true
		}
	}
	_, ok := s.matchStarterModelIn(s.registry, opt, true, false)
	return ok
}

func (s *viewState) isStarterOptionInstalled(opt starterOption) bool {
	return s.isStarterEngineInstalled(opt) && s.hasStarterModelInstalled(opt)
}

func (s *viewState) isStarterModelInstalled(opt starterOption) bool {
	if opt.Engine == "polystrata" {
		return s.isStarterOptionInstalled(opt)
	}
	return s.hasStarterModelInstalled(opt)
}

func (s *viewState) starterManagedVenvTarget(familyID string) (core.EngineFamilyCatalog, core.EngineRelease, core.EnginePlatformBuild, bool) {
	fam, ok := s.engineCatalogRegistry().FamilyByID(familyID)
	if !ok {
		return core.EngineFamilyCatalog{}, core.EngineRelease{}, core.EnginePlatformBuild{}, false
	}
	hostPlatform := s.downloadsHostPlatform()
	releases := fam.ReleasesForPlatform(hostPlatform, false)
	if len(releases) == 0 {
		return core.EngineFamilyCatalog{}, core.EngineRelease{}, core.EnginePlatformBuild{}, false
	}
	st := s.ensureDownloadsUI()
	rel := resolveEngineReleaseForInstall(st.selectedRelease[fam.ID], releases, hostPlatform)
	build := pickEngineBuildForPlatform(st, fam.ID, rel, hostPlatform)
	if !build.CanManagedVenvInstallOn(hostPlatform) {
		return core.EngineFamilyCatalog{}, core.EngineRelease{}, core.EnginePlatformBuild{}, false
	}
	return fam, rel, build, true
}

func (s *viewState) startStarterManagedVenvOption(opt starterOption, navigateToDownloads bool) {
	st := s.ensureDownloadsUI()
	engineInstalled, modelInstalled := s.isStarterEngineInstalled(opt), s.isStarterModelInstalled(opt)
	if engineInstalled && modelInstalled {
		return
	}
	s.collapseStarterAndOpenOverview(navigateToDownloads)
	if !engineInstalled {
		if fam, rel, build, ok := s.starterManagedVenvTarget(opt.Engine); ok {
			s.acquireManagedEngine(fam, rel, build)
		}
	}
	if !modelInstalled {
		if modelURL := starterModelURLForOption(opt, st.modelSource); modelURL != "" {
			s.acquireModelSource(modelURL, "")
		}
	}
}

func starterOptionRequiresQwen4(opt starterOption) bool {
	return strings.Contains(strings.ToLower(opt.ModelID+" "+opt.ModelTitle), "qwen4")
}

func starterLlamaCppEngineURL(hostPlatform, backend string, requiresQwen4 bool) string {
	id := ""
	if requiresQwen4 {
		switch hostPlatform {
		case "linux/amd64":
			id = "engine-upstream-b12973-linux-x64"
			if backend == "cuda" {
				id = "engine-upstream-b12973-linux-cuda-x64"
			}
		case "darwin/arm64":
			id = "engine-upstream-b12973-macos-arm64"
		}
	} else {
		switch hostPlatform {
		case "windows/amd64":
			id = "engine-windows-x64"
			if backend == "cuda" {
				id = "engine-windows-cuda-x64"
			}
		case "linux/amd64":
			id = "engine-linux-x64"
			if backend == "cuda" {
				id = "engine-linux-cuda-x64"
			}
		case "darwin/arm64":
			id = "engine-macos-arm64"
		case "darwin/amd64":
			id = "engine-macos-x64"
		}
	}
	if entry, ok := core.CatalogEntryByID(id); ok && entry.Downloadable() {
		return entry.URL
	}
	return ""
}

func starterNinferEngineIDForGPU(gpu *core.StarterRecommendationGPU) string {
	if gpu == nil {
		return ""
	}
	cc, name := strings.TrimSpace(gpu.ComputeCap), strings.ToLower(strings.TrimSpace(gpu.Name))
	switch {
	case strings.HasPrefix(cc, "12.") || strings.Contains(name, "rtx 50"):
		return "engine-ninfer-win-cuda-rtx50-x64"
	case cc == "8.9" || strings.Contains(name, "rtx 40") || strings.Contains(name, "l40") || strings.Contains(name, " l4"):
		return "engine-ninfer-win-cuda-rtx40-x64"
	case cc == "8.6" || cc == "8.0" || strings.Contains(name, "rtx 30") || strings.Contains(name, "a10"):
		return "engine-ninfer-win-cuda-rtx30-x64"
	case cc == "7.5" || strings.Contains(name, "rtx 20") || strings.Contains(name, "gtx 16") || strings.Contains(name, "t4"):
		return "engine-ninfer-win-cuda-rtx20-x64"
	default:
		return ""
	}
}

func starterDirectEngineURL(rec core.StarterRecommendation, hostPlatform string, opt starterOption) string {
	if opt.Engine == "ninfer" {
		if hostPlatform != "windows/amd64" {
			return ""
		}
		if id := starterNinferEngineIDForGPU(rec.GPU); id != "" {
			if entry, ok := core.CatalogEntryByID(id); ok && entry.Downloadable() {
				return entry.URL
			}
		}
		return ""
	}
	return starterLlamaCppEngineURL(hostPlatform, opt.Backend, starterOptionRequiresQwen4(opt))
}

func starterDirectDrawerTarget(reg *core.EngineCatalogRegistry, hostPlatform string, opt starterOption) (string, string, string) {
	famID := "llama-cpp"
	if opt.Engine == "ninfer" {
		famID = "ninfer"
	}
	if reg == nil {
		return famID, "", ""
	}
	fam, ok := reg.FamilyByID(famID)
	if !ok {
		return famID, "", ""
	}
	releases := fam.ReleasesForPlatform(hostPlatform, false)
	if len(releases) == 0 {
		return famID, "", ""
	}
	wantBackend := strings.ToLower(strings.TrimSpace(opt.Backend))
	pickBuild := func(rel core.EngineRelease) string {
		builds := rel.BuildsForPlatform(hostPlatform)
		if wantBackend != "" {
			for _, b := range builds {
				if strings.Contains(strings.ToLower(b.Variant), wantBackend) {
					return b.ID
				}
			}
		}
		if len(builds) > 0 {
			return builds[0].ID
		}
		return ""
	}
	if famID == "llama-cpp" && starterOptionRequiresQwen4(opt) {
		for _, rel := range releases {
			if rel.ID == "llama-cpp-upstream-b12973" {
				return famID, rel.ID, pickBuild(rel)
			}
		}
	}
	if wantBackend != "" {
		for _, rel := range releases {
			for _, b := range rel.BuildsForPlatform(hostPlatform) {
				if strings.Contains(strings.ToLower(b.Variant), wantBackend) {
					return famID, rel.ID, b.ID
				}
			}
		}
	}
	return famID, releases[0].ID, pickBuild(releases[0])
}

func starterModelURLForOption(opt starterOption, modelSource string) string {
	if entry, ok := core.CatalogEntryByID(opt.ModelID); ok {
		if modelSource == "modelscope" && entry.MirrorURL != "" {
			return entry.MirrorURL
		}
		if entry.URL != "" {
			return entry.URL
		}
	}
	modelURL := core.DefaultModelURL()
	if modelSource == "modelscope" {
		if entry, ok := core.CatalogEntryByURL(modelURL); ok && entry.MirrorURL != "" {
			return entry.MirrorURL
		}
	}
	return modelURL
}

func starterOptionHasModelScopeMirror(opt starterOption) bool {
	entry, ok := core.CatalogEntryByID(opt.ModelID)
	return ok && entry.MirrorURL != ""
}

func (s *viewState) findRunningStarterService(opt starterOption) (core.EngineState, bool) {
	model, ok := s.matchStarterInstalledModel(opt)
	if !ok {
		return core.EngineState{}, false
	}
	engineName := ""
	if eng, hasEng := s.matchStarterInstalledEngine(opt); hasEng {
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
		s.openServiceParamsDrawerForPreset(core.ServicePreset{Model: model.Name, Engine: eng.Name, ContextSize: ctxSize, ExtraArgs: extraArgs})
		return
	}
	s.launchOrRestartService(core.StandaloneStartRequest{Model: model.Name, Engine: eng.Name, ContextSize: ctxSize, ExtraArgs: extraArgs}, "")
}
