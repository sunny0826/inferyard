package core

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ServicePreset remembers launch parameters for a (NodeID, Model, Engine) combination.
// An optional PresetName allows saving multiple named profiles per (NodeID, Model, Engine).
// Local presets keep NodeID empty on disk for backward compatibility.
type ServicePreset struct {
	NodeID        string   `json:"node_id,omitempty"`
	PresetName    string   `json:"preset_name,omitempty"`
	Model         string   `json:"model"`
	Engine        string   `json:"engine"`
	Port          int      `json:"port,omitempty"`
	LANAccess     bool     `json:"lan_access,omitempty"`
	ContextSize   int64    `json:"context_size"`
	GPULayers     *int     `json:"gpu_layers,omitempty"`
	Threads       *int     `json:"threads,omitempty"`
	ExtraArgs     []string `json:"extra_args,omitempty"`
	LastStartedAt string   `json:"last_started_at,omitempty"`
}

func normalizePresetNodeID(nodeID string) string {
	trimmed := strings.TrimSpace(nodeID)
	if trimmed == "" || trimmed == LocalNodeID {
		return ""
	}
	return trimmed
}

// RecentServiceRecord aliases ServicePreset for callers referencing recent launches.
type RecentServiceRecord = ServicePreset

type servicePresetStore struct {
	Version int             `json:"version"`
	Presets []ServicePreset `json:"presets"`
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

// SanitizeExtraArgs rejects NUL bytes, trims whitespace per token and drops blank tokens.
func SanitizeExtraArgs(raw []string) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	out := make([]string, 0, len(raw))
	for _, arg := range raw {
		if strings.ContainsRune(arg, 0) {
			return nil, false
		}
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

func sanitizeExtraArgs(raw []string) ([]string, bool) { return SanitizeExtraArgs(raw) }

// HasForbiddenStandaloneExtraArgs reports whether args override managed model, host, port or context flags.
func HasForbiddenStandaloneExtraArgs(args []string) bool {
	return hasForbiddenExtraArgs(args, true, true, false)
}

// HasForbiddenRemoteExtraArgs matches remote node CLI validation where -C is lowercased to -c.
func HasForbiddenRemoteExtraArgs(args []string) bool {
	return hasForbiddenExtraArgs(args, true, true, true)
}

func normalizeLongFlagName(flagName string) string {
	if strings.HasPrefix(flagName, "--") {
		return strings.ReplaceAll(strings.ToLower(flagName), "_", "-")
	}
	return flagName
}

func hasForbiddenExtraArgs(args []string, blockHost, blockModel, remoteCLI bool) bool {
	for _, tok := range args {
		rawFlag, _, _ := strings.Cut(strings.TrimSpace(tok), "=")
		flagName := normalizeLongFlagName(rawFlag)
		if remoteCLI && rawFlag == "-C" {
			return true
		}
		switch flagName {
		case "--port", "-p", "-c", "--ctx-size", "--context-length", "--max-model-len":
			return true
		case "--model", "-m":
			if blockModel {
				return true
			}
		case "--host", "-H":
			if blockHost {
				return true
			}
		}
	}
	return false
}

func validateStoredSweepRequest(req StandaloneStartRequest) *ApiError {
	if strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.Engine) == "" || req.ContextSize <= 0 {
		return Err("invalid_input")
	}
	if req.Port < 0 || req.Port > 65535 {
		return Err("invalid_input")
	}
	if req.GPULayers != nil && *req.GPULayers < -1 {
		return Err("invalid_input")
	}
	if req.Threads != nil && *req.Threads <= 0 {
		return Err("invalid_input")
	}
	cleaned, ok := SanitizeExtraArgs(req.ExtraArgs)
	if !ok {
		return Err("invalid_input")
	}
	if apiErr := validateEngineArgsCredentials(cleaned); apiErr != nil {
		return apiErr
	}
	return nil
}

func validateStandaloneStartRequest(req StandaloneStartRequest) *ApiError {
	if apiErr := validateStoredSweepRequest(req); apiErr != nil {
		return apiErr
	}
	cleaned, _ := SanitizeExtraArgs(req.ExtraArgs)
	if hasForbiddenExtraArgs(cleaned, false, true, false) {
		return Err("invalid_input")
	}
	return nil
}

func isExtraValueToken(tok string) bool {
	return !strings.HasPrefix(tok, "-") || (len(tok) >= 2 && tok[1] >= '0' && tok[1] <= '9')
}

func replaceOrAppendFlag(args []string, names []string, flag string, value string) []string {
	match := func(token string) bool {
		norm := canonicalParamFlag(token)
		for _, n := range names {
			if norm == n {
				return true
			}
		}
		return false
	}
	matchPrefix := func(token string) bool {
		rawFlag, _, hasEq := strings.Cut(token, "=")
		if !hasEq {
			return false
		}
		norm := canonicalParamFlag(rawFlag)
		for _, n := range names {
			if norm == n {
				return true
			}
		}
		return false
	}
	out := make([]string, 0, len(args)+2)
	replaced := false
	for i := 0; i < len(args); i++ {
		if match(args[i]) {
			if !replaced {
				out = append(out, flag, value)
				replaced = true
			}
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if matchPrefix(args[i]) {
			if !replaced {
				out = append(out, flag, value)
				replaced = true
			}
			continue
		}
		out = append(out, args[i])
	}
	if !replaced {
		out = append(out, flag, value)
	}
	return out
}

func startupSupportsLlamaFlags(family string) bool {
	f := strings.TrimSpace(family)
	return f == "" || f == "llama-cpp"
}

// MergeExtraFlags merges extra CLI flags into args, replacing known single-value engine flags in place.
func MergeExtraFlags(family string, args []string, extra []string) []string {
	type replaceableSpec struct {
		names     []string
		canonical string
	}
	var specs []replaceableSpec
	switch strings.TrimSpace(family) {
	case "", "llama-cpp":
		specs = []replaceableSpec{
			{names: []string{"--n-gpu-layers", "-ngl", "--gpu-layers"}, canonical: "--n-gpu-layers"},
			{names: []string{"--threads", "-t"}, canonical: "--threads"},
			{names: []string{"--flash-attn", "-fa"}, canonical: "-fa"},
			{names: []string{"--cache-type-k", "-ctk"}, canonical: "-ctk"},
			{names: []string{"--cache-type-v", "-ctv"}, canonical: "-ctv"},
			{names: []string{"--parallel", "-np"}, canonical: "-np"},
		}
	case "vllm":
		specs = []replaceableSpec{
			{names: []string{"--gpu-memory-utilization", "--device-memory-utilization"}, canonical: "--gpu-memory-utilization"},
			{names: []string{"--tensor-parallel-size", "-tp"}, canonical: "--tensor-parallel-size"},
			{names: []string{"--kv-cache-dtype"}, canonical: "--kv-cache-dtype"},
			{names: []string{"--max-num-seqs"}, canonical: "--max-num-seqs"},
		}
	case "mlx-lm":
		specs = []replaceableSpec{
			{names: []string{"--max-tokens"}, canonical: "--max-tokens"},
		}
	}
	var passthrough []string
	for i := 0; i < len(extra); i++ {
		tok := extra[i]
		rawFlag, eqVal, hasEq := strings.Cut(tok, "=")
		normFlag := canonicalParamFlag(rawFlag)
		replaced := false
		for _, sp := range specs {
			for _, name := range sp.names {
				if !hasEq && normFlag == name && i+1 < len(extra) && isExtraValueToken(extra[i+1]) {
					args = replaceOrAppendFlag(args, sp.names, sp.canonical, extra[i+1])
					i++
					replaced = true
					break
				}
				if hasEq && normFlag == name {
					args = replaceOrAppendFlag(args, sp.names, sp.canonical, eqVal)
					replaced = true
					break
				}
			}
			if replaced {
				break
			}
		}
		if !replaced {
			passthrough = append(passthrough, tok)
		}
	}
	return append(args, passthrough...)
}

func applyStandaloneArgs(startup Startup, req StandaloneStartRequest) Startup {
	args := append([]string(nil), startup.Args...)
	if startupSupportsLlamaFlags(startup.Family) {
		if req.GPULayers != nil {
			args = replaceOrAppendFlag(args, []string{"--n-gpu-layers", "-ngl"}, "--n-gpu-layers", strconv.Itoa(*req.GPULayers))
		}
		if req.Threads != nil {
			args = replaceOrAppendFlag(args, []string{"--threads", "-t"}, "--threads", strconv.Itoa(*req.Threads))
		}
	}
	if cleaned, ok := sanitizeExtraArgs(req.ExtraArgs); ok && len(cleaned) > 0 {
		args = MergeExtraFlags(startup.Family, args, cleaned)
	}
	startup.Args = args
	startup.EngineName = req.Engine
	startup.ModelName = req.Model
	startup.PresetName = strings.TrimSpace(req.PresetName)
	startup.RequestedPort = req.Port
	startup.GPULayers = cloneIntPtr(req.GPULayers)
	startup.Threads = cloneIntPtr(req.Threads)
	if cleaned, ok := sanitizeExtraArgs(req.ExtraArgs); ok {
		startup.ExtraArgs = cleaned
	}
	if served := extractServedModelFromArgs(startup.Args); served != "" {
		startup.ServedModel = served
	}
	return startup
}

func portFromEndpoint(endpoint string) int {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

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

func loadServicePresetsStrict(path string) ([]ServicePreset, error) {
	if path == "" {
		return nil, Err("io_error")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return []ServicePreset{}, nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, Err("io_error")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, Err("io_error")
	}
	var store servicePresetStore
	if err := json.Unmarshal(raw, &store); err != nil {
		return nil, Err("io_error")
	}
	out := make([]ServicePreset, 0, len(store.Presets))
	for _, p := range store.Presets {
		p.Model = strings.TrimSpace(p.Model)
		p.Engine = strings.TrimSpace(p.Engine)
		if p.Model == "" || p.Engine == "" {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].LastStartedAt > out[j].LastStartedAt
	})
	return out, nil
}

func readServicePresetsFile(path string) []ServicePreset {
	out, err := loadServicePresetsStrict(path)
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
	existing, err := loadServicePresetsStrict(path)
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
	return writeServicePresetsFile(path, updated)
}
