package remotenode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	preparedRequestFile   = "_prepared_request.json"
	preparedConfigFile    = "_prepared_config.json"
	preparedBundleFile    = "_prepared_bundle.json"
	preparedFrozenPlanDir = "_prepared_frozen_plan"
)

type preparedCommandRequest struct {
	Command            string
	Loaded             *config.LoadedConfig
	ConfigPath         string
	FromRun            string
	EndpointURL        string
	ServerPID          *int
	ServiceBindingPath string
	FrozenPlan         string
	OutputRoot         string
}

func copyFrozenPlanBundle(source, destDir string) (string, error) {
	frozen, err := config.ReadFrozenPlan(source)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", err
	}
	artifacts := make(map[string][]byte, len(frozen.Artifacts))
	for k, v := range frozen.Artifacts {
		artifacts[k] = v
	}
	if err := collectFrozenPlanRefs(filepath.Dir(source), frozen.Plan, artifacts); err != nil {
		return "", err
	}
	for rel, raw := range artifacts {
		dst, lErr := evidence.LocalFile(destDir, rel)
		if lErr != nil {
			return "", lErr
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		if err := evidence.AtomicBytes(dst, raw); err != nil {
			return "", err
		}
	}
	planBytes, err := canonicaljson.MarshalCompact(frozen.Plan)
	if err != nil {
		return "", err
	}
	planFile := filepath.Join(destDir, "plan.json")
	if err := evidence.AtomicBytes(planFile, planBytes); err != nil {
		return "", err
	}
	return planFile, nil
}

func collectFrozenPlanRefs(sourceDir string, plan map[string]any, artifacts map[string][]byte) error {
	exp, _ := plan["experiment"].(map[string]any)
	var refs []map[string]any
	for _, w := range extractAnyMapSlice(exp["workloads"]) {
		for _, k := range []string{"config", "bundle"} {
			if ref, ok := w[k].(map[string]any); ok {
				refs = append(refs, ref)
			}
		}
	}
	for _, b := range extractAnyMapSlice(plan["runtime_bindings"]) {
		if ref, ok := b["config"].(map[string]any); ok {
			refs = append(refs, ref)
		}
	}
	for _, ref := range refs {
		rel := stringField(ref, "path")
		if rel == "" {
			continue
		}
		if _, exists := artifacts[rel]; exists {
			continue
		}
		_, raw, err := config.SourceBytes(sourceDir, ref)
		if err != nil {
			return err
		}
		artifacts[rel] = raw
	}
	return nil
}

func savePreparedCommandRequest(jobDir string, req preparedCommandRequest) error {
	var frozenCopy any
	if req.FrozenPlan != "" {
		copied, err := copyFrozenPlanBundle(req.FrozenPlan, filepath.Join(jobDir, preparedFrozenPlanDir))
		if err != nil {
			return err
		}
		frozenCopy = copied
	}
	var loadedPayload any
	if req.Loaded != nil {
		if err := writeFrozenConfigSnapshotFiles(jobDir, req.Loaded); err != nil {
			return err
		}
		loadedPayload = buildPreparedLoadedPayload(req.Loaded)
	}
	snapshot := map[string]any{
		"command":              req.Command,
		"from_run":             nullableString(req.FromRun),
		"endpoint_url":         nullableString(req.EndpointURL),
		"server_pid":           nullableIntPtr(req.ServerPID),
		"service_binding_path": nullableString(req.ServiceBindingPath),
		"output_root":          nullableString(req.OutputRoot),
		"frozen_plan":          frozenCopy,
		"loaded":               loadedPayload,
	}
	return writeAtomicPrivateJSON(filepath.Join(jobDir, preparedRequestFile), snapshot)
}

func writeFrozenConfigSnapshotFiles(jobDir string, loaded *config.LoadedConfig) error {
	bundlePath := filepath.Join(jobDir, preparedBundleFile)
	bundleRaw, err := canonicaljson.MarshalCompact(loaded.Bundle)
	if err != nil {
		return err
	}
	if err := evidence.AtomicBytes(bundlePath, bundleRaw); err != nil {
		return err
	}
	cfgClone, err := deepCloneJSONMap(loaded.Config)
	if err != nil {
		return err
	}
	bundleMap, _ := cfgClone["bundle"].(map[string]any)
	if bundleMap == nil {
		bundleMap = map[string]any{}
		cfgClone["bundle"] = bundleMap
	}
	bundleMap["path"] = bundlePath
	cfgRaw, err := canonicaljson.MarshalCompact(cfgClone)
	if err != nil {
		return err
	}
	return evidence.AtomicBytes(filepath.Join(jobDir, preparedConfigFile), cfgRaw)
}

func buildPreparedLoadedPayload(loaded *config.LoadedConfig) map[string]any {
	var b64 any
	if len(loaded.SourceData) > 0 {
		b64 = base64.StdEncoding.EncodeToString(loaded.SourceData)
	}
	return map[string]any{
		"source":                nullableString(loaded.Source),
		"config":                loaded.Config,
		"bundle":                loaded.Bundle,
		"source_data_b64":       b64,
		"source_media_type":     nullableString(loaded.SourceMediaType),
		"source_missing_reason": nullableString(loaded.SourceMissingReason),
	}
}

func loadPreparedCommandRequest(jobDir string) (*preparedCommandRequest, error) {
	reqPath := filepath.Join(jobDir, preparedRequestFile)
	if !isPlainRegularFile(reqPath) {
		return nil, nil
	}
	doc, err := readExistingJSONMap(reqPath)
	if err != nil || len(doc) == 0 {
		return nil, err
	}
	cmdName := stringField(doc, "command")
	if cmdName == "" {
		cmdName = "run"
	}
	req := &preparedCommandRequest{
		Command:            cmdName,
		FromRun:            stringField(doc, "from_run"),
		EndpointURL:        stringField(doc, "endpoint_url"),
		ServerPID:          extractOptionalInt(doc["server_pid"]),
		ServiceBindingPath: stringField(doc, "service_binding_path"),
		FrozenPlan:         stringField(doc, "frozen_plan"),
		OutputRoot:         stringField(doc, "output_root"),
	}
	cfgFile := filepath.Join(jobDir, preparedConfigFile)
	hasCfgFile := isPlainRegularFile(cfgFile)
	if rawLoaded, ok := doc["loaded"].(map[string]any); ok {
		loaded, lErr := decodePreparedLoadedConfig(rawLoaded)
		if lErr != nil {
			return nil, lErr
		}
		if !hasCfgFile {
			if err := writeFrozenConfigSnapshotFiles(jobDir, loaded); err != nil {
				return nil, err
			}
			hasCfgFile = true
		}
		req.Loaded = loaded
	}
	if hasCfgFile {
		req.ConfigPath = cfgFile
	}
	return req, nil
}

func normalizePreparedJSONMap(m map[string]any) (map[string]any, error) {
	raw, err := canonicaljson.MarshalCompact(m)
	if err != nil {
		return nil, err
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, err
	}
	out, ok := parsed.(map[string]any)
	if !ok {
		return nil, errors.New("corrupt prepared job snapshot")
	}
	return out, nil
}

func decodePreparedLoadedConfig(raw map[string]any) (*config.LoadedConfig, error) {
	cfgRaw, okCfg := raw["config"].(map[string]any)
	bndRaw, okBnd := raw["bundle"].(map[string]any)
	if !okCfg || !okBnd {
		return nil, errors.New("corrupt prepared job snapshot")
	}
	cfgMap, err := normalizePreparedJSONMap(cfgRaw)
	if err != nil {
		return nil, err
	}
	bndMap, err := normalizePreparedJSONMap(bndRaw)
	if err != nil {
		return nil, err
	}
	var srcData []byte
	if b64, ok := raw["source_data_b64"].(string); ok && b64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, err
		}
		srcData = decoded
	}
	return &config.LoadedConfig{
		Source:              stringField(raw, "source"),
		Config:              cfgMap,
		Bundle:              bndMap,
		SourceData:          srcData,
		SourceMediaType:     stringField(raw, "source_media_type"),
		SourceMissingReason: stringField(raw, "source_missing_reason"),
	}, nil
}

func deepCloneJSONMap(src map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableIntPtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}
