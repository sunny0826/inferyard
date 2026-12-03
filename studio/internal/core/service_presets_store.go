package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func (s *Service) presetsPath() string {
	u := s.userSettings()
	if w := workspaceRoot(u); w != nil && *w != "" {
		return filepath.Join(*w, "service-presets.json")
	}
	if s.settingsPath != "" {
		return filepath.Join(filepath.Dir(s.settingsPath), "service-presets.json")
	}
	return ""
}

func resolveServicePresetsPath(path string) (string, bool, error) {
	if path == "" {
		return "", false, Err("io_error")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return path, false, nil
	}
	if err != nil {
		return "", false, Err("io_error")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := Resolve(filepath.Dir(path), path)
		if err != nil {
			return "", false, Err("io_error")
		}
		targetInfo, err := os.Stat(resolved)
		if err != nil || !targetInfo.Mode().IsRegular() {
			return "", false, Err("io_error")
		}
		return resolved, true, nil
	}
	if !info.Mode().IsRegular() {
		return "", false, Err("io_error")
	}
	return path, true, nil
}

func loadServicePresets(path string, strictEntries bool) (string, []ServicePreset, error) {
	targetPath, exists, err := resolveServicePresetsPath(path)
	if err != nil {
		return "", nil, err
	}
	if !exists {
		return targetPath, []ServicePreset{}, nil
	}
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		return "", nil, Err("io_error")
	}
	var store servicePresetStore
	if strictEntries {
		var rawObj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rawObj); err != nil || rawObj == nil {
			return "", nil, Err("io_error")
		}
		if rawPresets, hasPresets := rawObj["presets"]; !hasPresets || string(bytes.TrimSpace(rawPresets)) == "null" {
			return "", nil, Err("io_error")
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&store); err != nil {
			return "", nil, Err("io_error")
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			return "", nil, Err("io_error")
		}
		if store.Version != 1 {
			return "", nil, Err("io_error")
		}
	} else if err := json.Unmarshal(raw, &store); err != nil {
		return "", nil, Err("io_error")
	}
	out := make([]ServicePreset, 0, len(store.Presets))
	for _, p := range store.Presets {
		p.Model = strings.TrimSpace(p.Model)
		p.Engine = strings.TrimSpace(p.Engine)
		if p.Model == "" || p.Engine == "" {
			if strictEntries {
				return "", nil, Err("io_error")
			}
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].LastStartedAt > out[j].LastStartedAt
	})
	return targetPath, out, nil
}

func readServicePresetsFile(path string) []ServicePreset {
	_, out, err := loadServicePresets(path, false)
	if err != nil {
		return []ServicePreset{}
	}
	return out
}

func writeServicePresetsFile(path string, presets []ServicePreset) error {
	if path == "" {
		return errors.New("presets path unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	sort.SliceStable(presets, func(i, j int) bool {
		return presets[i].LastStartedAt > presets[j].LastStartedAt
	})
	raw, err := json.MarshalIndent(servicePresetStore{Version: 1, Presets: presets}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "service-presets-*.json")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// RecentServices returns all remembered local (Model, Engine) service presets sorted by most recent first.
func (s *Service) RecentServices() []ServicePreset {
	return s.RecentNodeServices(LocalNodeID)
}

// ServicePresetFor looks up the remembered local launch preset for a (model, engine) pair.
func (s *Service) ServicePresetFor(model, engine string) (ServicePreset, bool) {
	return s.NodeServicePresetFor(LocalNodeID, model, engine)
}

func normalizeServicePreset(preset ServicePreset) (ServicePreset, error) {
	preset.NodeID = normalizePresetNodeID(preset.NodeID)
	preset.PresetName = strings.TrimSpace(preset.PresetName)
	if len([]rune(preset.PresetName)) > 64 || strings.ContainsRune(preset.PresetName, 0) {
		return ServicePreset{}, Err("invalid_input")
	}
	preset.Model = strings.TrimSpace(preset.Model)
	preset.Engine = strings.TrimSpace(preset.Engine)
	if preset.Model == "" || preset.Engine == "" {
		return ServicePreset{}, errors.New("model and engine are required")
	}
	if preset.Port < 0 || preset.Port > 65535 {
		return ServicePreset{}, Err("invalid_input")
	}
	if preset.GPULayers != nil && *preset.GPULayers < -1 {
		return ServicePreset{}, Err("invalid_input")
	}
	if preset.Threads != nil && *preset.Threads <= 0 {
		return ServicePreset{}, Err("invalid_input")
	}
	cleaned, ok := sanitizeExtraArgs(preset.ExtraArgs)
	if !ok {
		return ServicePreset{}, errors.New("invalid extra_args")
	}
	if apiErr := validateEngineArgsCredentials(cleaned); apiErr != nil {
		return ServicePreset{}, apiErr
	}
	if preset.LastStartedAt == "" {
		preset.LastStartedAt = now()
	}
	preset.GPULayers = cloneIntPtr(preset.GPULayers)
	preset.Threads = cloneIntPtr(preset.Threads)
	preset.ExtraArgs = cleaned
	return preset, nil
}

// SaveServicePreset persists or updates launch parameters for a (NodeID, Model, Engine, PresetName) combination.
func (s *Service) SaveServicePreset(preset ServicePreset) error {
	return s.saveServicePreset(preset, true)
}

// SaveServicePresetChecked saves a preset while refusing to overwrite an existing one unless allowOverwrite is true.
func (s *Service) SaveServicePresetChecked(preset ServicePreset, allowOverwrite bool) error {
	return s.saveServicePreset(preset, allowOverwrite)
}

func (s *Service) saveServicePreset(preset ServicePreset, allowOverwrite bool) error {
	normalized, err := normalizeServicePreset(preset)
	if err != nil {
		return err
	}
	preset = normalized

	s.presetsMu.Lock()
	defer s.presetsMu.Unlock()
	path := s.presetsPath()
	targetPath, existing, err := loadServicePresets(path, true)
	if err != nil {
		return err
	}
	updated := make([]ServicePreset, 0, len(existing)+1)
	replaced := false
	for _, item := range existing {
		if normalizePresetNodeID(item.NodeID) == preset.NodeID &&
			item.Model == preset.Model &&
			item.Engine == preset.Engine &&
			strings.TrimSpace(item.PresetName) == preset.PresetName {
			if !allowOverwrite {
				return Conflict("preset_exists")
			}
			updated = append(updated, preset)
			replaced = true
		} else {
			updated = append(updated, item)
		}
	}
	if !replaced {
		updated = append(updated, preset)
	}
	return writeServicePresetsFile(targetPath, updated)
}

// ServicePresetKey identifies a remembered launch preset within a single node scope.
type ServicePresetKey struct {
	Model      string
	Engine     string
	PresetName string
}

// DeleteServicePreset removes a remembered local service launch preset if present.
func (s *Service) DeleteServicePreset(model, engine, presetName string) error {
	return s.DeleteNodeServicePreset(LocalNodeID, model, engine, presetName)
}

func (s *Service) deleteNodeServicePresets(nodeID string, keys []ServicePresetKey) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	wantNode := normalizePresetNodeID(nodeID)
	targets := make(map[ServicePresetKey]bool, len(keys))
	for _, k := range keys {
		norm := ServicePresetKey{
			Model:      strings.TrimSpace(k.Model),
			Engine:     strings.TrimSpace(k.Engine),
			PresetName: strings.TrimSpace(k.PresetName),
		}
		if norm.Model == "" || norm.Engine == "" {
			continue
		}
		targets[norm] = true
	}
	if len(targets) == 0 {
		return 0, nil
	}

	s.presetsMu.Lock()
	defer s.presetsMu.Unlock()
	path := s.presetsPath()
	targetPath, exists, err := resolveServicePresetsPath(path)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	_, existing, err := loadServicePresets(targetPath, true)
	if err != nil {
		return 0, err
	}
	kept := make([]ServicePreset, 0, len(existing))
	removed := 0
	for _, item := range existing {
		if normalizePresetNodeID(item.NodeID) == wantNode && targets[ServicePresetKey{
			Model:      strings.TrimSpace(item.Model),
			Engine:     strings.TrimSpace(item.Engine),
			PresetName: strings.TrimSpace(item.PresetName),
		}] {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	if removed == 0 {
		return 0, nil
	}
	if err := writeServicePresetsFile(targetPath, kept); err != nil {
		return 0, err
	}
	return removed, nil
}
