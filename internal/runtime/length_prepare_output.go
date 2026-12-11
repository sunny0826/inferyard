package runtime

import (
	"os"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const lengthPrepareScope = "model_specific_performance_text_not_shared_quality_corpus"

func writePrepareLengthInitialArtifacts(
	outDir string,
	spec, cfg, binding, props, identity map[string]any,
) error {
	items := []struct {
		name string
		val  any
	}{
		{"spec.json", spec},
		{"config.frozen.json", cfg},
		{"service-binding.json", binding},
		{"service.props.json", props},
		{"identity.json", identity},
	}
	for _, item := range items {
		raw, err := canonicaljson.MarshalCompact(item.val)
		if err != nil {
			return err
		}
		if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(outDir, item.name), raw, false); err != nil {
			return err
		}
	}
	return nil
}

func finalizePrepareLengthOutputs(
	outDir string,
	fitRes FitLengthResult,
	sourceIdentity string,
) (map[string]any, bool, string, error) {
	if fitRes.Prompt != nil {
		if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(outDir, "prompt.txt"), []byte(*fitRes.Prompt), false); err != nil {
			return nil, false, outDir, err
		}
	}
	probes := fitRes.Probes
	if probes == nil {
		probes = []map[string]any{}
	}
	var selected any
	if fitRes.Selected != nil {
		selected = fitRes.Selected
	}
	sourceID := sourceIdentity
	if sourceID == "" {
		sourceID = defaultToolSourceID()
	}
	result := map[string]any{
		"status":             fitRes.Status,
		"selected":           selected,
		"probes":             probes,
		"tool_source_sha256": sourceID,
		"scope":              lengthPrepareScope,
		"limitations": []string{
			"preparation_not_benchmark",
			"requires_frozen_plan_and_runtime_recheck",
		},
	}
	if fitRes.Reason != "" {
		result["reason"] = fitRes.Reason
	}
	resBytes, err := canonicaljson.MarshalCompact(result)
	if err != nil {
		return nil, false, outDir, err
	}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(outDir, "result.json"), resBytes, false); err != nil {
		return nil, false, outDir, err
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, false, outDir, err
	}
	fileHashes := make(map[string]string, len(entries))
	for _, entry := range entries {
		full := evidence.JoinRaw(outDir, entry.Name())
		info, lErr := os.Lstat(full)
		if lErr != nil || !info.Mode().IsRegular() {
			continue
		}
		sha, _, sErr := evidence.SHA256File(full)
		if sErr != nil {
			return nil, false, outDir, sErr
		}
		fileHashes[entry.Name()] = sha
	}
	manifestBytes, err := canonicaljson.MarshalCompact(map[string]any{"files": fileHashes})
	if err != nil {
		return nil, false, outDir, err
	}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(outDir, "preparation-manifest.json"), manifestBytes, false); err != nil {
		return nil, false, outDir, err
	}
	return result, fitRes.Prompt != nil, outDir, nil
}
