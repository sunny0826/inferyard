package pages

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

// engineTrackKey identifies one side-by-side track inside a family (for example
// llama.cpp upstream vs the PrismML fork, CPU vs CUDA) so several versions of the
// same engine family sort next to each other without cross-comparing tracks.
func engineTrackKey(family, name, version, distribution string) string {
	familyID := strings.ToLower(strings.TrimSpace(family))
	if familyID == "" {
		familyID = strings.ToLower(strings.TrimSpace(name))
	}
	key := familyID
	for _, sample := range []string{name, version, distribution} {
		lower := strings.ToLower(sample)
		switch {
		case strings.Contains(lower, "prism"):
			key += ":prism"
		case strings.Contains(lower, "cuda"):
			key += ":cuda"
		}
	}
	return key
}

// orderedEngineRows keeps engines of one family adjacent and lists the newest
// version of each track first, so side-by-side llama.cpp builds stay readable.
func orderedEngineRows(engines []core.EngineAsset) []core.EngineAsset {
	out := append([]core.EngineAsset(nil), engines...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		trackA := engineTrackKey(a.Family, a.Name, a.Version, a.Distribution)
		trackB := engineTrackKey(b.Family, b.Name, b.Version, b.Distribution)
		if trackA != trackB {
			return trackA < trackB
		}
		if cmp, ok := core.CompareEngineVersions(a.Version, b.Version); ok && cmp != 0 {
			return cmp > 0
		}
		return a.Name < b.Name
	})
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
