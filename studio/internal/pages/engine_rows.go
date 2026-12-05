package pages

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

// engineTrackKey identifies one side-by-side track inside a family: the fork
// (upstream vs PrismML) and the compute backend are encoded once each, so a
// PrismML CUDA build never shares a track with the PrismML CPU build.
func engineTrackKey(family, name, version, distribution, backend string) string {
	familyID := strings.ToLower(strings.TrimSpace(family))
	if familyID == "" {
		familyID = strings.ToLower(strings.TrimSpace(name))
	}
	key := familyID
	if isPrismEngineText(name, version, distribution) {
		key += ":prism"
	}
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "cuda":
		key += ":cuda"
	case "metal":
		key += ":metal"
	case "cpu":
		key += ":cpu"
	}
	return key
}

func isPrismEngineText(values ...string) bool {
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), "prism") {
			return true
		}
	}
	return false
}

// orderedEngineRows keeps engines of one family adjacent and lists the newest
// version of each track first, so side-by-side llama.cpp builds stay readable.
// Versions that cannot be parsed sort after comparable ones, which keeps the
// ordering transitive.
func orderedEngineRows(engines []core.EngineAsset) []core.EngineAsset {
	out := append([]core.EngineAsset(nil), engines...)
	type sortKey struct {
		track     string
		version   string
		parseable bool
	}
	keys := make([]sortKey, len(out))
	for i, eng := range out {
		keys[i].track = engineTrackKey(eng.Family, eng.Name, eng.Version, eng.Distribution, eng.Backend)
		keys[i].version = eng.Version
		_, keys[i].parseable = core.CompareEngineVersions(eng.Version, eng.Version)
	}
	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		a, b := keys[order[x]], keys[order[y]]
		if a.track != b.track {
			return a.track < b.track
		}
		if a.parseable != b.parseable {
			return a.parseable
		}
		if a.parseable {
			if cmp, ok := core.CompareEngineVersions(a.version, b.version); ok && cmp != 0 {
				return cmp > 0
			}
		}
		return out[order[x]].Name < out[order[y]].Name
	})
	sorted := make([]core.EngineAsset, len(out))
	for i, idx := range order {
		sorted[i] = out[idx]
	}
	return sorted
}

func (s *viewState) engineHomepageURL(eng core.EngineAsset) string {
	return core.EngineFamilyHomepageURL(eng.Family, eng.Name, eng.Version, eng.Distribution)
}

// engineHomepageButton opens the engine project homepage in the browser.
func (s *viewState) engineHomepageButton(c *ui.Context, eng core.EngineAsset) {
	homepage := s.engineHomepageURL(eng)
	if homepage == "" {
		return
	}
	label := trf(c, "models.engine.action.homepage_label", "name", eng.Name)
	outlineIconButton(c, remixicon.ExternalLink, label).Label(label).OnClick(func() {
		s.openDownloadURL(c, eng.Name, homepage)
	})
}
