package pages

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

var modelParamSizeRe = regexp.MustCompile(`(?i)(?:^|[-_.\s])(\d+(?:\.\d+)?[BM])(?:$|[-_.\s])`)

// formatModelBrandArch normalizes architecture identifiers to canonical brand casing (typography-4).
func formatModelBrandArch(arch string) string {
	trimmed := strings.TrimSpace(arch)
	if trimmed == "" {
		return ""
	}
	canon := map[string]string{
		"qwen":           "Qwen",
		"qwen2":          "Qwen2",
		"qwen2.5":        "Qwen2.5",
		"qwen3":          "Qwen3",
		"llama":          "Llama",
		"llama3":         "Llama 3",
		"bonsai":         "Bonsai",
		"ternary-bonsai": "Ternary-Bonsai",
		"smollm2":        "SmolLM2",
		"deepseek":       "DeepSeek",
		"deepseek2":      "DeepSeek2",
		"gemma":          "Gemma",
		"gemma2":         "Gemma 2",
		"gemma3":         "Gemma 3",
		"mistral":        "Mistral",
		"phi":            "Phi",
		"phi3":           "Phi-3",
		"phi4":           "Phi-4",
		"lfm2":           "LFM2",
	}
	if pretty, ok := canon[strings.ToLower(trimmed)]; ok {
		return pretty
	}
	return trimmed
}

func modelCatalogRepoSlug(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if strings.EqualFold(u.Host, "modelscope.cn") && len(parts) >= 3 && parts[0] == "models" {
		return parts[1] + "/" + parts[2]
	}
	if len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return u.Host
}

func modelSourceHostLabel(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch {
	case strings.Contains(host, "huggingface.co"):
		return "Hugging Face"
	case strings.Contains(host, "modelscope.cn"):
		return "ModelScope"
	default:
		return u.Host
	}
}

type modelHomepageLink struct {
	URL         string
	SourceLabel string
}

func modelHomepageSourceKey(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch {
	case strings.Contains(host, "huggingface.co"):
		return core.DownloadSourceHuggingFace
	case strings.Contains(host, "modelscope.cn"):
		return core.DownloadSourceModelScope
	default:
		return ""
	}
}

func appendModelHomepageLink(links []modelHomepageLink, rawURL, sourceLabel string) []modelHomepageLink {
	cleanURL := strings.TrimSpace(rawURL)
	if cleanURL == "" {
		return links
	}
	if sourceLabel == "" {
		sourceLabel = modelSourceHostLabel(cleanURL)
	}
	normURL := strings.TrimRight(strings.ToLower(cleanURL), "/")
	sourceKey := modelHomepageSourceKey(cleanURL)
	for _, existing := range links {
		if strings.TrimRight(strings.ToLower(existing.URL), "/") == normURL {
			return links
		}
		if sourceKey != "" && modelHomepageSourceKey(existing.URL) == sourceKey {
			return links
		}
	}
	return append(links, modelHomepageLink{URL: cleanURL, SourceLabel: sourceLabel})
}

func modelCatalogHomepages(entry core.CatalogEntry, preferredSource string) []modelHomepageLink {
	var links []modelHomepageLink
	activeURL, activeLabel := modelCatalogSource(entry, preferredSource)
	if repo := modelCatalogRepoURL(activeURL); repo != "" {
		links = appendModelHomepageLink(links, repo, activeLabel)
	}
	if repo := modelCatalogRepoURL(entry.URL); repo != "" {
		label := modelSourceHostLabel(repo)
		if label == "" {
			label = "Hugging Face"
		}
		links = appendModelHomepageLink(links, repo, label)
	}
	if entry.MirrorURL != "" {
		if repo := modelCatalogRepoURL(entry.MirrorURL); repo != "" {
			links = appendModelHomepageLink(links, repo, modelCatalogMirrorLabel(entry))
		}
	}
	if len(links) == 0 && entry.HomepageURL != "" {
		links = appendModelHomepageLink(links, entry.HomepageURL, modelSourceHostLabel(entry.HomepageURL))
	}
	return links
}

func (s *viewState) matchCatalogEntryForModel(m core.ModelAsset) (core.CatalogEntry, bool) {
	normalize := func(v string) string {
		for _, key := range []string{"downloads.model.title_suffix.gguf", "downloads.model.title_suffix.directory", "downloads.model.title_suffix.ninfer"} {
			v = strings.TrimSuffix(v, l10n.TR(key))
			v = strings.TrimSuffix(v, l10n.T(l10n.LanguageZhHans, key))
			v = strings.TrimSuffix(v, l10n.T(l10n.LanguageEn, key))
		}
		v = strings.ToLower(strings.TrimSpace(v))
		v = strings.TrimSuffix(v, ".gguf")
		v = strings.TrimSuffix(v, ".ninfer")
		v = strings.TrimSuffix(v, " (directory model)")
		v = strings.TrimSuffix(v, " (ninfer container)")
		return strings.TrimSpace(v)
	}
	candidates := []string{normalize(m.Name), normalize(remotePathBase(m.Path))}
	for _, entry := range core.Catalog() {
		if entry.Kind != core.CatalogModel {
			continue
		}
		entryTitle := normalize(modelCatalogTitle(entry))
		entryFile := ""
		if u, err := url.Parse(entry.URL); err == nil {
			entryFile = normalize(path.Base(u.Path))
		}
		for _, cand := range candidates {
			if cand == "" {
				continue
			}
			if cand == entryTitle || (entryFile != "" && cand == entryFile) {
				return entry, true
			}
		}
	}
	return core.CatalogEntry{}, false
}

func (s *viewState) installedModelHomepages(m core.ModelAsset, preferredSource string) (links []modelHomepageLink, matched *core.CatalogEntry) {
	if m.SourceURL != "" {
		if repo := modelCatalogRepoURL(m.SourceURL); repo != "" {
			links = appendModelHomepageLink(links, repo, modelSourceHostLabel(repo))
		}
		if entry, ok := core.CatalogEntryByURL(m.SourceURL); ok {
			e := entry
			matched = &e
		}
	}
	for _, task := range s.downloads {
		if task.Kind != "model" || !modelAssetMatchesOutDir(m.Path, task.OutDir) {
			continue
		}
		for _, src := range []string{task.SourceUrl, task.RequestedSourceUrl} {
			if repo := modelCatalogRepoURL(src); repo != "" {
				links = appendModelHomepageLink(links, repo, modelSourceHostLabel(repo))
				if matched == nil {
					if entry, ok := core.CatalogEntryByURL(src); ok {
						e := entry
						matched = &e
					}
				}
			}
		}
	}
	if matched == nil {
		if entry, ok := s.matchCatalogEntryForModel(m); ok {
			e := entry
			matched = &e
		}
	}
	if matched != nil {
		for _, link := range modelCatalogHomepages(*matched, preferredSource) {
			links = appendModelHomepageLink(links, link.URL, link.SourceLabel)
		}
	}
	return links, matched
}

func (s *viewState) remoteInstalledModelHomepages(node core.NodeSnapshot, m core.ModelAsset, preferredSource string) (links []modelHomepageLink, matched *core.CatalogEntry) {
	if m.SourceURL != "" {
		if repo := modelCatalogRepoURL(m.SourceURL); repo != "" {
			links = appendModelHomepageLink(links, repo, modelSourceHostLabel(repo))
		}
		if entry, ok := core.CatalogEntryByURL(m.SourceURL); ok {
			e := entry
			matched = &e
		}
	}
	if len(links) == 0 {
		for i := len(node.Downloads) - 1; i >= 0; i-- {
			task := node.Downloads[i]
			if task.Kind != "model" || task.State != "done" || !remoteModelAssetMatchesOutPath(m.Path, task.OutPath) {
				continue
			}
			if repo := modelCatalogRepoURL(task.SourceURL); repo != "" {
				links = appendModelHomepageLink(links, repo, modelSourceHostLabel(repo))
				if matched == nil {
					if entry, ok := core.CatalogEntryByURL(task.SourceURL); ok {
						e := entry
						matched = &e
					}
				}
				break
			}
		}
	}
	if matched == nil {
		if entry, ok := s.matchCatalogEntryForModel(m); ok {
			e := entry
			matched = &e
		}
	}
	if matched != nil {
		for _, link := range modelCatalogHomepages(*matched, preferredSource) {
			links = appendModelHomepageLink(links, link.URL, link.SourceLabel)
		}
	}
	return links, matched
}

func remoteModelAssetMatchesOutPath(assetPath, outPath string) bool {
	norm := func(raw string) string {
		clean := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"), "/")
		return clean
	}
	a := norm(assetPath)
	o := norm(outPath)
	if a == "" || o == "" {
		return false
	}
	if strings.EqualFold(a, o) {
		return true
	}
	if len(o) >= 2 && o[1] == ':' {
		return strings.HasPrefix(strings.ToLower(a), strings.ToLower(o)+"/")
	}
	return strings.HasPrefix(a, o+"/")
}

func inferModelParamBadge(name string) string {
	m := modelParamSizeRe.FindStringSubmatch(name)
	if len(m) < 2 {
		return ""
	}
	return strings.ToUpper(m[1])
}

func inferModelQuantBadge(name string) string {
	upper := strings.ToUpper(name)
	for _, tag := range []string{
		"PTQ1_0", "PQ2_0", "IQ2_XXS", "IQ3_XXS", "IQ4_XS",
		"Q2_K", "Q3_K_XL", "Q3_K_M", "Q4_K_M", "Q4_K_S", "Q4_0",
		"Q5_K_M", "Q5_K_S", "Q6_K", "Q8_0", "FP16", "BF16", "4BIT", "4-BIT", "8BIT", "8-BIT",
	} {
		if strings.Contains(upper, tag) {
			if tag == "4BIT" {
				return "4-bit"
			}
			if tag == "8BIT" {
				return "8-bit"
			}
			return tag
		}
	}
	return ""
}

func localModelCompatEngineLabel(format string) string {
	switch format {
	case "directory":
		return "mlx-lm / vLLM"
	case "strata_pack":
		return "PolyStrata"
	default:
		return "llama.cpp / LM Studio"
	}
}

func localModelSummaryText(c *ui.Context, m core.ModelAsset) string {
	formatLabel := core.ModelFormatLabel(m.Format)
	if formatLabel == "" {
		formatLabel = "GGUF"
	}
	return trf(c, "models.card.local_summary",
		"format", formatLabel,
		"engines", localModelCompatEngineLabel(m.Format),
	)
}

func localModelParentDirName(p string) string {
	cleaned := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
	if cleaned == "" {
		return ""
	}
	dir := path.Dir(cleaned)
	if dir == "" || dir == "." || dir == "/" {
		return ""
	}
	base := path.Base(dir)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return base
}
