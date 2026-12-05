package pages

import (
	"regexp"
	"sort"
	"strconv"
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

// engineVersionShape groups versions by the format they parse as, so rows whose
// versions cannot be compared against each other keep a fixed relative order.
// Prerelease labels contribute their per-segment kind (numeric vs literal), because
// two different literal labels such as "alpha" and "beta" are not safely ordered
// against each other, while two versions sharing a shape always compare cleanly.
func engineVersionShape(version string) string {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		return "9-empty"
	}
	if _, ok := core.CompareEngineVersions(trimmed, trimmed); !ok {
		return "8-unparseable"
	}
	if _, ok := core.CompareEngineVersions(trimmed, "v0.0.0"); !ok {
		return "2-build"
	}
	// Build metadata after "+" is not a prerelease label.
	if plus := strings.Index(trimmed, "+"); plus >= 0 {
		trimmed = trimmed[:plus]
	}
	idx := strings.Index(trimmed, "-")
	if idx < 0 {
		return "1-semver"
	}
	var shape strings.Builder
	shape.WriteString("1-semver")
	for _, part := range strings.Split(strings.ToLower(trimmed[idx+1:]), ".") {
		if _, err := strconv.Atoi(part); err == nil {
			shape.WriteString(".n")
			continue
		}
		shape.WriteString(".l:" + part)
	}
	return shape.String()
}

// semverCorePattern captures the numeric core of a semantic version so display
// ordering can compare it before any prerelease label is considered.
var semverCorePattern = regexp.MustCompile(`(?i)^v?(\d+)\.(\d+)(?:\.(\d+))?`)

// engineSemverCore returns the numeric core of a semantic version.
func engineSemverCore(version string) ([3]int, bool) {
	m := semverCorePattern.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := 1; i <= 3; i++ {
		if m[i] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i])
		if err != nil {
			return [3]int{}, false
		}
		out[i-1] = n
	}
	return out, true
}

func compareSemverCore(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// orderedEngineRows keeps engines of one family adjacent and lists the newest
// version of each track first, so side-by-side llama.cpp builds stay readable.
// Rows are ordered by track, then semantic core, then the shared version
// comparison, then version shape, then name. Comparing the core first keeps a
// newer release above an older one regardless of labels, and the shared
// comparison still decides pairs the core leaves equal (for example "rc" against
// "rc.1"). Shape only breaks the remaining ties, where versions are not
// comparable at all, so the ordering stays transitive.
func orderedEngineRows(engines []core.EngineAsset) []core.EngineAsset {
	type row struct {
		eng     core.EngineAsset
		track   string
		core    [3]int
		hasCore bool
		shape   string
	}
	rows := make([]row, len(engines))
	for i, eng := range engines {
		shape := engineVersionShape(eng.Version)
		coreKey, hasCore := [3]int{}, false
		if strings.HasPrefix(shape, "1-semver") {
			coreKey, hasCore = engineSemverCore(eng.Version)
		}
		rows[i] = row{
			eng:     eng,
			track:   engineTrackKey(eng.Family, eng.Name, eng.Version, eng.Distribution, eng.Backend),
			core:    coreKey,
			hasCore: hasCore,
			shape:   shape,
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.track != b.track {
			return a.track < b.track
		}
		if a.hasCore != b.hasCore {
			return a.hasCore
		}
		if a.hasCore {
			if cmp := compareSemverCore(a.core, b.core); cmp != 0 {
				return cmp > 0
			}
		}
		if cmp, ok := core.CompareEngineVersions(a.eng.Version, b.eng.Version); ok && cmp != 0 {
			return cmp > 0
		}
		if a.shape != b.shape {
			return a.shape < b.shape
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
