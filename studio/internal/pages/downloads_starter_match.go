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
	normHay := normalizeMatchToken(hay)
	normFam := normalizeMatchToken(fam)
	normSize := normalizeMatchToken(size)
	return normFam != "" && normSize != "" && strings.Contains(normHay, normFam) && strings.Contains(normHay, normSize)
}

var polystrataKnownQuantSizes = []string{
	"ud-q4_k_m", "ud-q3_k_m", "ud-q2_k_xl", "ud-q3_k_xl", "ud-q4_k_xl",
	"iq1_m", "q2_0", "iq3_xxs", "iq3_s",
}

func strataAssetConflictsWithSize(asset core.ModelAsset, wantSize string) bool {
	hay := strataAssetPrimaryText(asset)
	normHay := normalizeMatchToken(hay)
	normWant := normalizeMatchToken(wantSize)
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

func (s *viewState) isStarterEngineInstalled(opt starterOption) bool {
	switch opt.Engine {
	case "polystrata", "mlx-lm", "vllm", "ninfer":
		return s.isEngineFamilyInstalled(opt.Engine)
	}
	wantBackend := strings.ToLower(strings.TrimSpace(opt.Backend))
	modelHay := strings.ToLower(opt.ModelID + " " + opt.ModelTitle)
	requiresPrism := strings.Contains(modelHay, "ptq1_0") || strings.Contains(modelHay, "pq2_0") ||
		strings.Contains(modelHay, "ptq1") || strings.Contains(modelHay, "pq2")
	requiresQwen4 := strings.Contains(modelHay, "qwen4")
	for _, eng := range s.registry.Engines {
		isLlama := eng.Family == "llama-cpp" || (eng.Family == "" && strings.Contains(strings.ToLower(eng.Name), "llama"))
		if !isLlama {
			continue
		}
		if requiresPrism && core.IsNonPrismLlamaEngine(eng) {
			continue
		}
		check, checked := s.checks.Engines[eng.Name]
		if checked && check.State == core.EngineCheckIneligible {
			continue
		}
		if requiresQwen4 && !core.SupportsQwen4LlamaEngine(eng) &&
			!(checked && check.State == core.EngineCheckEligible && core.SupportsQwen4LlamaVersion(check.Release, check.Version)) {
			continue
		}
		if wantBackend == "" || wantBackend == "cpu" {
			return true
		}
		if checked && check.State == core.EngineCheckEligible {
			if strings.EqualFold(strings.TrimSpace(check.Mode), wantBackend) || check.Modes[wantBackend] {
				return true
			}
			if strings.TrimSpace(check.Mode) != "" || len(check.Modes) > 0 {
				continue
			}
		}
		if wantBackend == "cuda" {
			hay := strings.ToLower(eng.Name + " " + eng.Path)
			if strings.Contains(hay, "cuda") {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func (s *viewState) isStarterOptionInstalled(opt starterOption) bool {
	if opt.Engine == "polystrata" {
		if !s.isEngineFamilyInstalled("polystrata") {
			return false
		}
		fam := strings.ToLower(strings.TrimSpace(opt.Family))
		size := strings.ToLower(strings.TrimSpace(opt.Size))
		availableStrata := map[string]core.ModelAsset{}
		for _, m := range s.registry.Models {
			if !m.Available || m.Format != "strata_pack" {
				continue
			}
			if cleaned := cleanMatchPath(m.Path); cleaned != "" {
				availableStrata[cleaned] = m
			}
			if strataAssetMatches(strataAssetPrimaryText(m), fam, size) {
				return true
			}
		}
		if len(availableStrata) == 0 {
			return false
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
				return true
			}
		}
		return false
	}
	return s.isStarterEngineInstalled(opt) && s.isStarterModelInstalled(opt)
}

func (s *viewState) isStarterModelInstalled(opt starterOption) bool {
	if opt.Engine == "polystrata" {
		return s.isStarterOptionInstalled(opt)
	}
	entry, ok := core.CatalogEntryByID(opt.ModelID)
	if !ok {
		return false
	}
	if s.isModelEntryDownloaded(entry) {
		return true
	}
	if opt.ModelFormat == "directory" || opt.Engine == "mlx-lm" || opt.Engine == "vllm" {
		if u, err := url.Parse(strings.TrimSpace(entry.URL)); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 2 {
				repoToken := normalizeMatchToken(parts[1])
				for _, m := range s.registry.Models {
					if !m.Available {
						continue
					}
					if repoToken != "" && strings.Contains(normalizeMatchToken(m.Name+" "+m.Path), repoToken) {
						return true
					}
				}
			}
		}
		return false
	}
	wantFile := ""
	if u, err := url.Parse(strings.TrimSpace(entry.URL)); err == nil {
		base := strings.TrimSpace(path.Base(u.Path))
		lowBase := strings.ToLower(base)
		if strings.HasSuffix(lowBase, ".gguf") || strings.HasSuffix(lowBase, ".ninfer") {
			wantFile = lowBase
		}
	}
	if wantFile == "" {
		return false
	}
	for _, m := range s.registry.Models {
		if !m.Available {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(m.Name), wantFile) ||
			strings.EqualFold(filepath.Base(strings.TrimSpace(m.Path)), wantFile) {
			return true
		}
	}
	return false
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
	engineInstalled := s.isStarterEngineInstalled(opt)
	modelInstalled := s.isStarterModelInstalled(opt)
	if engineInstalled && modelInstalled {
		return
	}
	if navigateToDownloads {
		s.setStarterPanelExpanded(false)
		s.selected = "library"
	}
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
	var id string
	if requiresQwen4 {
		switch hostPlatform {
		case "windows/amd64":
			if backend != "cuda" {
				id = "engine-upstream-b12973-win-x64"
			}
		case "linux/amd64":
			if backend == "cuda" {
				id = "engine-upstream-b12973-linux-cuda-x64"
			} else {
				id = "engine-upstream-b12973-linux-x64"
			}
		case "darwin/arm64":
			id = "engine-upstream-b12973-macos-arm64"
		case "darwin/amd64":
			id = "engine-upstream-b12973-macos-x64"
		default:
			return ""
		}
		if id == "" {
			return ""
		}
		if entry, ok := core.CatalogEntryByID(id); ok && entry.Downloadable() {
			return entry.URL
		}
		return ""
	}
	switch hostPlatform {
	case "windows/amd64":
		if backend == "cuda" {
			id = "engine-windows-cuda-x64"
		} else {
			id = "engine-windows-x64"
		}
	case "linux/amd64":
		if backend == "cuda" {
			id = "engine-linux-cuda-x64"
		} else {
			id = "engine-linux-x64"
		}
	case "darwin/arm64":
		id = "engine-macos-arm64"
	case "darwin/amd64":
		id = "engine-macos-x64"
	default:
		return ""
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
	cc := strings.TrimSpace(gpu.ComputeCap)
	name := strings.ToLower(strings.TrimSpace(gpu.Name))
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
	if famID == "llama-cpp" && starterOptionRequiresQwen4(opt) {
		for _, rel := range releases {
			if rel.ID != "llama-cpp-upstream-b12973" {
				continue
			}
			builds := rel.BuildsForPlatform(hostPlatform)
			if wantBackend != "" {
				for _, b := range builds {
					if strings.Contains(strings.ToLower(b.Variant), wantBackend) {
						return famID, rel.ID, b.ID
					}
				}
			}
			if len(builds) > 0 {
				return famID, rel.ID, builds[0].ID
			}
			return famID, rel.ID, ""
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
	firstBuilds := releases[0].BuildsForPlatform(hostPlatform)
	if len(firstBuilds) > 0 {
		return famID, releases[0].ID, firstBuilds[0].ID
	}
	return famID, releases[0].ID, ""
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
	if entry, ok := core.CatalogEntryByID(opt.ModelID); ok {
		return entry.MirrorURL != ""
	}
	return false
}
