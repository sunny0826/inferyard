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

var (
	buildVersionPattern    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])b(\d{3,})(?:[^0-9]|$)`)
	engineSemverKeyPattern = regexp.MustCompile(`(?i)^v?(\d+)\.(\d+)(?:\.(\d+))?(?:-([0-9a-zA-Z.-]+))?(?:\.post(\d+))?$`)
	// PEP 440 style release candidates used by Python packages, e.g. 0.32.2rc1.
	pep440CandidatePattern = regexp.MustCompile(`(?i)^v?(\d+)\.(\d+)(?:\.(\d+))?(?:(a|b|rc)(\d+))$`)
)

// engineVersionKey is a total display order for one version string. It is
// derived only from the version itself, so rows compare consistently no matter
// which pair the sort happens to ask about.
type engineVersionKey struct {
	class int // 0 semver, 1 build number, 2 unparseable
	nums  [3]int
	pre   []string
	post  int
	raw   string
}

func parseEngineVersionKey(version string) engineVersionKey {
	trimmed := strings.TrimSpace(version)
	key := engineVersionKey{raw: trimmed, class: 2}
	if trimmed == "" {
		return key
	}
	// Build metadata after "+" does not affect version precedence.
	if plus := strings.Index(trimmed, "+"); plus >= 0 {
		trimmed = strings.TrimSpace(trimmed[:plus])
		key.raw = trimmed
	}
	if m := pep440CandidatePattern.FindStringSubmatch(trimmed); m != nil {
		key.class = 0
		for i := 1; i <= 3; i++ {
			if m[i] == "" {
				continue
			}
			n, err := strconv.Atoi(m[i])
			if err != nil {
				return engineVersionKey{raw: trimmed, class: 2}
			}
			key.nums[i-1] = n
		}
		n, err := strconv.Atoi(m[5])
		if err != nil {
			return engineVersionKey{raw: trimmed, class: 2}
		}
		// PEP 440 orders a < b < rc, then by candidate number.
		key.pre = []string{strings.ToLower(m[4]), strconv.Itoa(n)}
		return key
	}
	if m := engineSemverKeyPattern.FindStringSubmatch(trimmed); m != nil {
		key.class = 0
		for i := 1; i <= 3; i++ {
			if m[i] == "" {
				continue
			}
			n, err := strconv.Atoi(m[i])
			if err != nil {
				return engineVersionKey{raw: trimmed, class: 2}
			}
			key.nums[i-1] = n
		}
		if m[5] != "" {
			post, err := strconv.Atoi(m[5])
			if err != nil {
				return engineVersionKey{raw: trimmed, class: 2}
			}
			key.post = post
		}
		if m[4] != "" {
			key.pre = strings.Split(strings.ToLower(m[4]), ".")
		}
		return key
	}
	if m := buildVersionPattern.FindStringSubmatch(trimmed); m != nil {
		n, err := strconv.Atoi(m[1])
		if err == nil && n > 0 {
			key.class = 1
			key.nums[0] = n
		}
	}
	return key
}

// compareEngineVersionKeys orders two version keys newest first as a total
// order: numeric fields first, then prerelease segments. A release outranks any
// prerelease of the same base version; between two prereleases a shorter prefix
// has lower precedence, numeric segments rank below alphanumeric ones, numeric
// segments compare numerically and alphanumeric ones as text.
func compareEngineVersionKeys(a, b engineVersionKey) int {
	if a.class != b.class {
		if a.class < b.class {
			return 1
		}
		return -1
	}
	for i := 0; i < len(a.nums); i++ {
		if a.nums[i] != b.nums[i] {
			if a.nums[i] > b.nums[i] {
				return 1
			}
			return -1
		}
	}
	// A release without a prerelease label outranks a prerelease of the same base.
	if len(a.pre) == 0 || len(b.pre) == 0 {
		if len(a.pre) != len(b.pre) {
			if len(a.pre) == 0 {
				return 1
			}
			return -1
		}
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		if cmp := comparePrereleaseSegment(a.pre[i], b.pre[i]); cmp != 0 {
			return cmp
		}
	}
	if len(a.pre) != len(b.pre) {
		if len(a.pre) < len(b.pre) {
			return -1
		}
		return 1
	}
	if a.post != b.post {
		if a.post > b.post {
			return 1
		}
		return -1
	}
	if a.raw != b.raw {
		if a.raw < b.raw {
			return 1
		}
		return -1
	}
	return 0
}

// comparePrereleaseSegment follows SemVer precedence: numeric identifiers rank
// below alphanumeric ones, numeric ones compare numerically, and alphanumeric
// ones compare as text.
func comparePrereleaseSegment(a, b string) int {
	numA, errA := strconv.Atoi(a)
	numB, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		if numA != numB {
			if numA > numB {
				return 1
			}
			return -1
		}
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	default:
		if a != b {
			if a > b {
				return 1
			}
			return -1
		}
	}
	return 0
}

// orderedEngineRows keeps engines of one family adjacent and lists the newest
// version of each track first, so side-by-side llama.cpp builds stay readable.
// Rows are ordered by track, then by a total version key derived from the
// version alone, then by name, so the result does not depend on input order.
func orderedEngineRows(engines []core.EngineAsset) []core.EngineAsset {
	type row struct {
		eng   core.EngineAsset
		track string
		key   engineVersionKey
	}
	rows := make([]row, len(engines))
	for i, eng := range engines {
		rows[i] = row{
			eng:   eng,
			track: engineTrackKey(eng.Family, eng.Name, eng.Version, eng.Distribution, eng.Backend),
			key:   parseEngineVersionKey(eng.Version),
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.track != b.track {
			return a.track < b.track
		}
		if cmp := compareEngineVersionKeys(a.key, b.key); cmp != 0 {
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
