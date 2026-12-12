package pages

import (
	"cmp"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

// Preserve catalog order as the last tie breaker. Never compare measured
// throughput across different machines as if it came from a local run.
type catalogRank struct {
	local, speed                     float64
	sameHardware, ready, comfortable bool
}

func (a catalogRank) beats(b catalogRank, fast bool) bool {
	if fast && a.speed != b.speed {
		return a.speed > b.speed
	}
	if (a.local > 0) != (b.local > 0) {
		return a.local > 0
	}
	if a.sameHardware != b.sameHardware {
		return a.sameHardware
	}
	if a.comfortable != b.comfortable {
		return a.comfortable
	}
	if a.ready != b.ready {
		return a.ready
	}
	return false
}

func (s *viewState) filteredRecommendation(families []inferyard.ModelCatalogFamily, st *modelCatalogUIState) int {
	best := -1
	var rank catalogRank
	hw := st.snapshots[pick(s.remoteView(), s.activeNodeID(), "local")].Hardware
	for i, fam := range families {
		v := fam.BestVariant
		plan := s.catalogLaunchFor(fam, v)
		if plan.fit.Level == "incompatible" || (st.engineName != "" && !plan.ready) {
			continue
		}
		r := catalogRank{ready: plan.installed && plan.ready, comfortable: plan.fit.Level != "tight" && plan.fit.Level != "hybrid"}
		if ev := v.Evidence; ev != nil {
			r.sameHardware = hw.GPULabel != "" && strings.EqualFold(ev.HardwareLabel, hw.GPULabel)
			r.speed = variantSpeedTPS(v)
		}
		if r.ready {
			r.local = s.modelEngineEvidence(plan.model).EngineSpeeds()[core.NormalizeEvidenceEngineKey(plan.engine.Family)].TokensPerSecond
			r.speed = cmp.Or(r.local, r.speed)
		}
		if best < 0 || r.beats(rank, st.intentFilter == "fast") {
			best, rank = i, r
		}
	}
	return best
}

// Narrow the cached spotlight for the current launch budget, without editing
// the catalog snapshot. A running service can consume memory after discovery.
func (s *viewState) launchableSpotlight(snap inferyard.ModelCatalogSnapshot) inferyard.ModelCatalogSnapshot {
	if snap.Spotlight.Primary == nil {
		return snap
	}
	primary := *snap.Spotlight.Primary
	sides := snap.Spotlight.SidePicks
	snap.Spotlight = inferyard.ModelCatalogSpotlight{}
	seen := map[string]bool{}
	try := func(pick inferyard.ModelCatalogSpotlightPick) {
		if seen[pick.FamilyID] {
			return
		}
		seen[pick.FamilyID] = true
		fam, ok := findCatalogFamily(snap.Families, pick.FamilyID)
		if !ok || s.catalogLaunchFor(fam, fam.BestVariant).fit.Level == "incompatible" {
			return
		}
		if snap.Spotlight.Primary == nil {
			pick.Role = "primary"
			snap.Spotlight.Primary = &pick
			return
		}
		snap.Spotlight.SidePicks = append(snap.Spotlight.SidePicks, pick)
	}
	try(primary)
	for _, p := range sides {
		try(p)
	}
	if snap.Spotlight.Primary == nil {
		for _, fam := range snap.Families {
			if fam.CurationTier != "verified" || fam.BestVariant.Fit.Level == "incompatible" {
				continue
			}
			try(inferyard.ModelCatalogSpotlightPick{FamilyID: fam.ID, ArtifactID: fam.BestVariant.ID})
			if snap.Spotlight.Primary != nil {
				break
			}
		}
	}
	return snap
}

// Filter private result slices only. The cached catalog's hardware ratings stay intact.
func (s *viewState) checkLaunchBudgets(candidates, excluded []inferyard.ModelCatalogFamily) ([]inferyard.ModelCatalogFamily, []inferyard.ModelCatalogFamily) {
	keep := candidates[:0]
	for _, fam := range candidates {
		plan := s.catalogLaunchFor(fam, fam.BestVariant)
		if plan.fit.Level == "incompatible" {
			fam.BestVariant.Fit = plan.fit
			excluded = append(excluded, fam)
		} else {
			keep = append(keep, fam)
		}
	}
	return keep, excluded
}
