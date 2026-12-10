package core

import (
	"cmp"
	"sort"
	"strings"
)

func compareNewestTrackEngine(cur, best EngineAsset, stateByName map[string]string) int {
	if d := cmp.Compare(engineEligibilityRank(stateByName[cur.Name]), engineEligibilityRank(stateByName[best.Name])); d != 0 {
		return d
	}
	if d := CompareEngineVersionLabels(cur.Version, best.Version); d != 0 {
		return d
	}
	if cur.IsDefault != best.IsDefault {
		if cur.IsDefault {
			return 1
		}
		return -1
	}
	return -CompareEngineTiebreak(cur, best)
}

func newestTrackEngineName(list []EngineAsset, stateByName map[string]string) string {
	best := list[0]
	for _, cur := range list[1:] {
		if compareNewestTrackEngine(cur, best, stateByName) > 0 {
			best = cur
		}
	}
	return best.Name
}

// CleanupCandidateEngines returns superseded managed & deletable engines within familyID.
// For each track in the family, it preserves any default engine, the newest non-ineligible
// engine, and all non-managed/non-deletable engines.
func CleanupCandidateEngines(familyID string, engines []EngineAsset, stateByName map[string]string) []EngineAsset {
	wantFamily := EngineFamilyKey(familyID, familyID)
	byTrack := map[string][]EngineAsset{}
	for _, eng := range engines {
		if EngineFamilyKey(eng.Family, eng.Name) != wantFamily {
			continue
		}
		track := cmp.Or(strings.TrimSpace(eng.TrackKey), EngineDefaultTrackKey(eng))
		byTrack[track] = append(byTrack[track], eng)
	}
	tracks := make([]string, 0, len(byTrack))
	for track := range byTrack {
		tracks = append(tracks, track)
	}
	sort.Strings(tracks)

	var candidates []EngineAsset
	for _, track := range tracks {
		list := byTrack[track]
		if len(list) <= 1 {
			continue
		}
		newestName := newestTrackEngineName(list, stateByName)
		var trackCands []EngineAsset
		for _, eng := range list {
			if !eng.IsDefault && eng.Name != newestName && eng.Managed && eng.Deletable {
				trackCands = append(trackCands, eng)
			}
		}
		sort.SliceStable(trackCands, func(i, j int) bool {
			if d := CompareEngineVersionLabels(trackCands[j].Version, trackCands[i].Version); d != 0 {
				return d < 0
			}
			return CompareEngineTiebreak(trackCands[i], trackCands[j]) < 0
		})
		candidates = append(candidates, trackCands...)
	}
	return candidates
}

// OldEngineCleanupItem describes one verified managed engine slated for batch cleanup.
type OldEngineCleanupItem struct {
	Name             string
	Version          string
	TrackKey         string
	TargetPath       string
	Fingerprint      string
	ReclaimableBytes *int64
}

// OldEngineCleanupPlan aggregates verified superseded engines within one engine family.
type OldEngineCleanupPlan struct {
	FamilyID      string
	Items         []OldEngineCleanupItem
	TotalBytes    int64
	HasSizedItems bool
}

// InspectOldEngineCleanup inspects all superseded managed engines in familyID so the UI
// can present an accurate confirmation list and reclaimable size before deletion.
func (s *Service) InspectOldEngineCleanup(familyID string) (OldEngineCleanupPlan, *ApiError) {
	wantFamily := EngineFamilyKey(familyID, familyID)
	if wantFamily == "" {
		return OldEngineCleanupPlan{}, Err("invalid_request")
	}
	reg := s.Registry()
	stateByPath := s.engineCheckStatesByPath()
	stateByName := make(map[string]string, len(reg.Engines))
	for _, eng := range reg.Engines {
		stateByName[eng.Name] = stateByPath[cleanOrCanonical(eng.Path)]
	}
	candidates := CleanupCandidateEngines(wantFamily, reg.Engines, stateByName)
	plan := OldEngineCleanupPlan{FamilyID: wantFamily}
	for _, eng := range candidates {
		info, apiErr := s.InspectDeleteAsset("engine", eng.Name)
		if apiErr != nil {
			continue
		}
		item := OldEngineCleanupItem{
			Name:             eng.Name,
			Version:          cmp.Or(EngineDisplayVersion(eng), eng.Version),
			TrackKey:         eng.TrackKey,
			TargetPath:       info.TargetPath,
			Fingerprint:      info.Fingerprint,
			ReclaimableBytes: info.ReclaimableBytes,
		}
		if info.ReclaimableBytes != nil {
			plan.TotalBytes += *info.ReclaimableBytes
			plan.HasSizedItems = true
		}
		plan.Items = append(plan.Items, item)
	}
	return plan, nil
}

// CleanupOldEngines deletes each verified engine from an OldEngineCleanupPlan.
func (s *Service) CleanupOldEngines(items []OldEngineCleanupItem) (int, *ApiError) {
	if len(items) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	busy := s.assetWorkspaceBusyLocked()
	s.mu.Unlock()
	if busy {
		return 0, workspaceBusyError()
	}
	deleted := 0
	for _, item := range items {
		if apiErr := s.DeleteManagedAssetVerified("engine", item.Name, item.TargetPath, item.Fingerprint); apiErr != nil {
			return deleted, apiErr
		}
		deleted++
	}
	return deleted, nil
}
