package pages

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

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
	pep440CandidatePattern = regexp.MustCompile(`(?i)^v?(\d+)\.(\d+)(?:\.(\d+))?(?:(a|b|rc)(\d+))$`)
)

type engineVersionKey struct {
	class int
	nums  [3]int
	pre   []string
	post  int
	raw   string
}

func parseSemverTriplet(m []string) ([3]int, bool) {
	var nums [3]int
	for i := 1; i <= 3; i++ {
		if m[i] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i])
		if err != nil {
			return [3]int{}, false
		}
		nums[i-1] = n
	}
	return nums, true
}

func parseEngineVersionKey(version string) engineVersionKey {
	trimmed := strings.TrimSpace(version)
	key := engineVersionKey{raw: trimmed, class: 2}
	if trimmed == "" {
		return key
	}
	if plus := strings.Index(trimmed, "+"); plus >= 0 {
		trimmed = strings.TrimSpace(trimmed[:plus])
		key.raw = trimmed
	}
	if m := pep440CandidatePattern.FindStringSubmatch(trimmed); m != nil {
		nums, ok := parseSemverTriplet(m)
		n, err := strconv.Atoi(m[5])
		if ok && err == nil {
			key.class, key.nums, key.pre = 0, nums, []string{strings.ToLower(m[4]), strconv.Itoa(n)}
		}
		return key
	}
	if m := engineSemverKeyPattern.FindStringSubmatch(trimmed); m != nil {
		nums, ok := parseSemverTriplet(m)
		if !ok {
			return key
		}
		if m[5] != "" {
			post, err := strconv.Atoi(m[5])
			if err != nil {
				return key
			}
			key.post = post
		}
		key.class, key.nums = 0, nums
		if m[4] != "" {
			key.pre = strings.Split(strings.ToLower(m[4]), ".")
		}
		return key
	}
	if m := buildVersionPattern.FindStringSubmatch(trimmed); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			key.class, key.nums[0] = 1, n
		}
	}
	return key
}

func compareEngineVersionKeys(a, b engineVersionKey) int {
	if d := cmp.Compare(b.class, a.class); d != 0 {
		return d
	}
	for i := range a.nums {
		if d := cmp.Compare(a.nums[i], b.nums[i]); d != 0 {
			return d
		}
	}
	if len(a.pre) == 0 || len(b.pre) == 0 {
		if len(a.pre) != len(b.pre) {
			if len(a.pre) == 0 {
				return 1
			}
			return -1
		}
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		if d := comparePrereleaseSegment(a.pre[i], b.pre[i]); d != 0 {
			return d
		}
	}
	return cmp.Or(cmp.Compare(len(a.pre), len(b.pre)), cmp.Compare(a.post, b.post), cmp.Compare(b.raw, a.raw))
}

func comparePrereleaseSegment(a, b string) int {
	numA, errA := strconv.Atoi(a)
	numB, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		return cmp.Compare(numA, numB)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	default:
		return cmp.Compare(a, b)
	}
}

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

func (s *viewState) engineHomepageButton(c *ui.Context, eng core.EngineAsset) {
	homepage := core.EngineFamilyHomepageURL(eng.Family, eng.Name, eng.Version, eng.Distribution)
	if homepage == "" {
		return
	}
	label := trf(c, "models.engine.action.homepage_label", "name", eng.Name)
	outlineIconButton(c, remixicon.ExternalLink, label).Label(label).OnClick(func() {
		s.openDownloadURL(c, eng.Name, homepage)
	})
}

type previewEngineUpdateMode interface {
	checkEngineUpdates()
	startEngineUpdate(eng core.EngineAsset, upd core.EngineUpdateInfo)
}

func (s *viewState) applyEngineUpdatesStatus(status core.EngineUpdatesStatus, manual bool) {
	s.engineUpdateStatus = status
	if status.Updates != nil {
		s.engineUpdates = status.Updates
	}
	if status.State != core.EngineUpdateCheckReady || status.UpdatableCount <= 0 {
		return
	}
	sig, labels := engineUpdatesNotificationSummary(status.Updates)
	if sig == "" || sig == s.engineUpdateNotifiedSig {
		return
	}
	s.engineUpdateNotifiedSig = sig
	if manual {
		return
	}
	s.pushNotification(studioNotification{
		Key:   "engine-updates:" + sig,
		Title: l10n.TR("notif.engine_updates.available.title"),
		Body:  l10n.TRf("notif.engine_updates.available.body", "count", status.UpdatableCount, "engines", strings.Join(labels, ", ")),
		Kind:  stateInfo,
		Primary: &notificationAction{
			Label:   l10n.TR("notif.action.view_engines"),
			OnClick: func() { s.navigateTo("engines", "") },
		},
	})
}

func engineUpdatesNotificationSummary(updates map[string]core.EngineUpdateInfo) (string, []string) {
	type groupItem struct{ key, label, latest string }
	groups := map[string]groupItem{}
	covered := map[string]bool{}
	for _, info := range updates {
		gKey := cmp.Or(info.Family, info.Engine)
		if info.Distribution != "" {
			gKey += ":" + info.Distribution
		}
		if !info.HasUpdate {
			if strings.TrimSpace(info.InstalledVersion) != "" && strings.TrimSpace(info.LatestVersion) != "" {
				covered[gKey] = true
			}
			continue
		}
		label := engineFamilyTitle(info.Family, info.Engine)
		if info.LatestVersion != "" {
			label = fmt.Sprintf("%s %s", label, info.LatestVersion)
		}
		groups[gKey] = groupItem{key: gKey, label: label, latest: info.LatestVersion}
	}
	var keys, sigParts, labels []string
	for k := range groups {
		if !covered[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		item := groups[k]
		sigParts = append(sigParts, item.key+"="+item.latest)
		labels = append(labels, item.label)
	}
	return strings.Join(sigParts, "|"), labels
}

func (s *viewState) engineUpdateChecking() bool {
	return s.engineUpdateStatus.State == core.EngineUpdateCheckChecking || s.actionBusy("check-engine-updates")
}

func (s *viewState) engineUpdateTaskActive(eng core.EngineAsset, upd core.EngineUpdateInfo) bool {
	for _, task := range s.downloads {
		if task.State != "downloading" {
			continue
		}
		switch task.Kind {
		case "engine_update":
			if task.OutName == eng.Name {
				return true
			}
		case "engine":
			if upd.DownloadURL != "" && task.SourceUrl == upd.DownloadURL {
				return true
			}
		case "polystrata":
			if upd.Family == "polystrata" {
				return true
			}
		}
	}
	return false
}

func (s *viewState) checkEngineUpdatesAction() {
	if s.preview != nil {
		if pm, ok := s.preview.(previewEngineUpdateMode); ok {
			pm.checkEngineUpdates()
		}
		return
	}
	checkFn := s.engineUpdateCheckFn
	if checkFn == nil {
		if s.service == nil {
			return
		}
		checkFn = s.service.CheckEngineUpdates
	}
	s.workAs("check-engine-updates", func() (string, *core.ApiError) {
		ctx := s.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		status, err := checkFn(ctx)
		if err != nil {
			return "", err
		}
		s.updateView(func() { s.applyEngineUpdatesStatus(status, true) })
		if status.UpdatableCount > 0 {
			return l10n.TRf("models.engine.toast.check_found", "count", status.UpdatableCount), nil
		}
		return l10n.TR("models.engine.toast.check_up_to_date"), nil
	})
}

func (s *viewState) startOneClickEngineUpdate(eng core.EngineAsset, upd core.EngineUpdateInfo) {
	if s.preview != nil {
		if pm, ok := s.preview.(previewEngineUpdateMode); ok {
			pm.startEngineUpdate(eng, upd)
		}
		return
	}
	runFn := s.engineUpdateRunFn
	if runFn == nil {
		if s.service == nil {
			return
		}
		runFn = s.service.UpdateEngine
	}
	s.workDownload(func() (string, *core.ApiError) {
		if _, err := runFn(eng.Name); err != nil {
			return "", err
		}
		return l10n.TRf("models.engine.toast.update_started", "name", eng.Name), nil
	})
}

func (s *viewState) renderEngineUpdateCheckButton(c *ui.Context) {
	checking := s.activeEngineUpdateChecking()
	refreshIconButton(c, tr(c, "models.engine.action.check_updates"), checking).
		Disabled(s.busy || checking || !s.activeNodeOnline()).
		OnClick(s.checkActiveEngineUpdates)
}
