package core

import (
	"fmt"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"strings"
)

func remotePathBase(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), `/\`)
	if trimmed == "" {
		return ""
	}
	idx := strings.LastIndexAny(trimmed, `/\`)
	if idx < 0 {
		return trimmed
	}
	return trimmed[idx+1:]
}

func remotePathParent(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), `/\`)
	idx := strings.LastIndexAny(trimmed, `/\`)
	if idx <= 0 {
		return ""
	}
	return trimmed[:idx]
}

func remotePathInsideRoot(target, root string) bool {
	isWin := strings.Contains(target, `\`) || strings.Contains(root, `\`)
	t := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(target), `\`, "/"), "/")
	r := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(root), `\`, "/"), "/")
	if isWin {
		t = strings.ToLower(t)
		r = strings.ToLower(r)
	}
	if t == "" || r == "" || t == r {
		return false
	}
	return strings.HasPrefix(t, r+"/")
}

func remoteEngineDisplayName(eng inferyard.ScannedEngine, seen map[string]int) string {
	family := strings.TrimSpace(eng.Family)
	version := strings.TrimSpace(eng.Distribution)
	if version == "" {
		version = strings.TrimSpace(eng.Version)
	}
	base := ""
	switch {
	case family != "" && version != "":
		base = family + " · " + version
	case family != "":
		base = family
	default:
		parent := remotePathBase(remotePathParent(eng.Path))
		if parent != "" && !strings.EqualFold(parent, "engine") && !strings.EqualFold(parent, "bin") {
			base = parent
		} else {
			base = remotePathBase(eng.Path)
		}
	}
	if base == "" {
		base = eng.Path
	}
	seen[base]++
	if seen[base] > 1 {
		return fmt.Sprintf("%s #%d", base, seen[base])
	}
	return base
}

// remoteModelDeletable prefers the node's own verdict (covers previous download
// directories) and falls back to the primary root for nodes that do not report it.
func remoteModelDeletable(m inferyard.ScannedModel, primaryRoot string) bool {
	if m.Deletable != nil {
		return *m.Deletable
	}
	return remotePathInsideRoot(m.Path, primaryRoot)
}

func projectNodeRegistry(snap NodeSnapshot) (Registry, []registryEntry, map[string]string) {
	reg := Registry{
		Refreshing: snap.AssetsSnapshot.AssetsRefreshing || snap.Refreshing,
		ModelError: snap.AssetsSnapshot.AssetsError,
	}
	if root := strings.TrimSpace(snap.Record.ModelsRoot); root != "" {
		reg.ModelRoots = append(reg.ModelRoots, root)
	}
	for _, extra := range snap.Record.ExtraModelsRoots {
		if trimmed := strings.TrimSpace(extra); trimmed != "" {
			reg.ModelRoots = append(reg.ModelRoots, trimmed)
		}
	}

	var scanned *inferyard.AssetScan
	if snap.AssetsSnapshot.Parsed != nil {
		scanned = snap.AssetsSnapshot.Parsed
	} else if len(snap.AssetsSnapshot.Snapshot) > 0 {
		if parsed, err := inferyard.ParseAssetScan(snap.AssetsSnapshot.Snapshot); err == nil {
			scanned = &parsed
		}
	}
	reg.ScanIncomplete = scanned == nil || snap.AssetsSnapshot.AssetsError != nil
	if scanned == nil {
		return reg, nil, nil
	}

	if scanned.TotalModelBytes != nil {
		reg.TotalModelBytes = *scanned.TotalModelBytes
	}
	for _, r := range scanned.Roots {
		if r.Kind == "models" && r.DiskFreeBytes != nil {
			v := *r.DiskFreeBytes
			reg.DiskFreeBytes = &v
			break
		}
	}

	primaryRoot := strings.TrimSpace(snap.Record.ModelsRoot)
	for _, m := range scanned.Models {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = remotePathBase(m.Path)
		}
		if m.SizeBytes != nil && scanned.TotalModelBytes == nil {
			reg.TotalModelBytes += *m.SizeBytes
		}
		reg.Models = append(reg.Models, ModelAsset{
			Name:          name,
			Format:        m.Format,
			SizeBytes:     m.SizeBytes,
			Architecture:  str(m.Architecture),
			ContextLength: m.ContextLength,
			Available:     m.Available,
			Reason:        str(m.Reason),
			Path:          m.Path,
			DeletePath:    strings.TrimSpace(m.DeletePath),
			Deletable:     remoteModelDeletable(m, primaryRoot),
		})
	}

	entries := make([]registryEntry, 0, len(scanned.Engines))
	versionByName := make(map[string]string, len(scanned.Engines))
	seenNames := map[string]int{}
	for _, e := range scanned.Engines {
		name := remoteEngineDisplayName(e, seenNames)
		family := normalizeCatalogFamilyID(e.Family, name, e.Path)
		if family == "" {
			family = strings.TrimSpace(e.Family)
		}
		installMode := strings.TrimSpace(e.InstallMode)
		if installMode == "" {
			if strings.EqualFold(remotePathBase(e.Path), "installation.json") {
				installMode = "managed_venv"
			} else {
				installMode = "binary"
			}
		}
		kind := "binary"
		if installMode == "managed_venv" || strings.EqualFold(remotePathBase(e.Path), "installation.json") {
			kind = "local_installation"
		}
		managed := e.Managed != nil && *e.Managed
		deletable := e.Deletable != nil && *e.Deletable
		source := l10n.TR("core.registry.source.local_engine")
		if managed {
			source = l10n.TR("core.registry.source.managed")
		}
		asset := EngineAsset{
			Name:         name,
			Family:       family,
			Kind:         kind,
			Source:       source,
			Managed:      managed,
			InstallMode:  installMode,
			Python:       strings.TrimSpace(e.Python),
			Version:      strings.TrimSpace(e.Version),
			Distribution: strings.TrimSpace(e.Distribution),
			Backend:      DetectEngineBackend(family, e.Path, name, strings.TrimSpace(e.Distribution), "", strings.TrimSpace(snap.Record.Platform), false),
			Path:         e.Path,
			DeletePath:   strings.TrimSpace(e.DeletePath),
			Deletable:    deletable,
		}
		reg.Engines = append(reg.Engines, asset)
		if asset.Version != "" {
			versionByName[name] = asset.Version
		}
		entry := registryEntry{
			path:        e.Path,
			rawPath:     e.Path,
			family:      family,
			receipt:     str(e.Receipt),
			displayName: name,
			engine:      asset,
		}
		if kind == "local_installation" {
			entry.installation = e.Path
		}
		entries = append(entries, entry)
	}
	if len(reg.Engines) > 0 {
		reg.DefaultEngine = reg.Engines[0].Name
	}
	return reg, entries, versionByName
}

// ProjectNodeRegistry projects a NodeSnapshot into a Registry without requiring a live Service.
func ProjectNodeRegistry(snap NodeSnapshot) Registry {
	reg, _, _ := projectNodeRegistry(snap)
	return reg
}

// NodeRegistry returns a unified Registry view for local or a paired remote node.
func (s *Service) NodeRegistry(nodeID string) (Registry, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.Registry(), nil
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return Registry{}, apiErr
	}
	reg, _, _ := projectNodeRegistry(snap)
	return reg, nil
}
