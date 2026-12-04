package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func computeBackendStateKind(backend string) stateKind {
	switch core.ComputeBackendClass(backend) {
	case "gpu":
		return stateInfo
	case "cpu":
		return stateWarning
	default:
		return stateNeutral
	}
}

// computeBackendBadge renders a prominent CPU / GPU · <Backend> badge when backend is known.
func computeBackendBadge(c *ui.Context, backend string) bool {
	label := core.ComputeBackendLabel(backend)
	if label == "" {
		return false
	}
	kind := computeBackendStateKind(backend)
	if svg, _ := resolveBrandBackendIcon(backend); svg == nil {
		inlineBadge(c, label, kind, badgeOptions{Style: badgeSoft, Size: sizeSM})
		return true
	}
	t := tokens(c)
	scale := stateScale(c, kind)
	pill := ui.Row(c).Shrink(0).AlignSelf(ui.Center).AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Full).Label(label)
	if c.Preferences().HighContrast {
		pill.Background(t.Color.Surface).Border(1, scale.Border)
	} else {
		pill.Background(scale.SubtleBg).Border(1, ui.Color{})
	}
	pill.Children(func() {
		renderBrandBackendIcon(c, backend, 12, scale.Fg)
		ui.Text(c, label).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
	})
	return true
}

// computeBackendBadges renders one badge per distinct backend in a single or multi-backend variant string.
func computeBackendBadges(c *ui.Context, raw string) {
	for _, b := range core.ComputeBackendList(raw) {
		computeBackendBadge(c, b)
	}
}

// computeBackendChoiceLabel prefixes a selector option label with [CPU] or [GPU · <Backend>]
// so the compute mode stays visible even when long engine names are truncated.
func computeBackendChoiceLabel(name, backend string) string {
	label := core.ComputeBackendLabel(backend)
	if label == "" {
		return name
	}
	if strings.HasPrefix(name, "["+label+"]") {
		return name
	}
	return "[" + label + "] " + name
}

func (s *viewState) engineComputeBackend(eng core.EngineAsset) string {
	if !s.remoteView() {
		if b := core.BackendFromEligibility(s.eligibility(eng.Name)); b != "" {
			return b
		}
	}
	if b := core.NormalizeComputeBackend(eng.Backend); b != "" {
		return b
	}
	return core.DetectEngineBackend(eng.Family, eng.Path, eng.Name, eng.Distribution, "", "", false)
}

func (s *viewState) engineComputeBackendByName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	for _, eng := range s.activeRegistry().Engines {
		if eng.Name == trimmed {
			return s.engineComputeBackend(eng)
		}
	}
	return core.NormalizeComputeBackend(trimmed)
}

func (s *viewState) serviceComputeBackend(state core.EngineState) string {
	var asset *core.EngineAsset
	for i := range s.activeRegistry().Engines {
		eng := &s.activeRegistry().Engines[i]
		if (state.EngineName != "" && eng.Name == state.EngineName) ||
			(state.Executable != "" && cleanMatchPath(eng.Path) == cleanMatchPath(state.Executable)) {
			asset = eng
			break
		}
	}
	var el *core.EngineEligibility
	if !s.remoteView() && asset != nil {
		v := s.eligibility(asset.Name)
		el = &v
	}
	return core.DetectServiceBackend(state, asset, el)
}

// reportSummaryBackends returns the deduplicated list of normalized backends in a report summary.
func reportSummaryBackends(report core.ReportSummary) []string {
	seen := map[string]bool{}
	var out []string
	for _, run := range report.RunSummaries {
		b := core.NormalizeComputeBackend(run.Backend)
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		out = append(out, b)
	}
	return out
}

func (s *viewState) speedTaskBackend(r *speedTask) string {
	if r == nil {
		return ""
	}
	if r.backend != "" {
		return r.backend
	}
	if r.selectionEngine != "" {
		if b := s.engineComputeBackendByName(r.selectionEngine); b != "" {
			return b
		}
	}
	if r.engine != "" {
		return s.engineComputeBackendByName(r.engine)
	}
	return ""
}
