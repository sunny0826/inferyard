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
	if core.IsPrismLlamaEngine(name, version, distribution) {
		key += ":prism"
	}
	if b := strings.ToLower(strings.TrimSpace(backend)); b != "" {
		key += ":" + b
	}
	return key
}

// engineVersionScheme groups versions by the format they parse as, so rows that
// cannot be compared against each other keep a stable relative order.
func engineVersionScheme(version string) int {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		return 3
	}
	if _, ok := core.CompareEngineVersions(trimmed, trimmed); !ok {
		return 2
	}
	if _, ok := core.CompareEngineVersions(trimmed, "v0.0.0"); ok {
		return 0
	}
	return 1
}

// orderedEngineRows keeps engines of one family adjacent and lists the newest
// version of each track first, so side-by-side llama.cpp builds stay readable.
// Rows are ordered by track, then version scheme, then version, then name, which
// keeps the ordering transitive even when version formats are mixed.
func orderedEngineRows(engines []core.EngineAsset) []core.EngineAsset {
	type row struct {
		eng    core.EngineAsset
		track  string
		scheme int
	}
	rows := make([]row, len(engines))
	for i, eng := range engines {
		rows[i] = row{
			eng:    eng,
			track:  engineTrackKey(eng.Family, eng.Name, eng.Version, eng.Distribution, eng.Backend),
			scheme: engineVersionScheme(eng.Version),
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.track != b.track {
			return a.track < b.track
		}
		if a.scheme != b.scheme {
			return a.scheme < b.scheme
		}
		if cmp, ok := core.CompareEngineVersions(a.eng.Version, b.eng.Version); ok && cmp != 0 {
			return cmp > 0
		}
		return a.eng.Name < b.eng.Name
	})
	out := make([]core.EngineAsset, len(rows))
	for i, r := range rows {
		out[i] = r.eng
	}
	return out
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
