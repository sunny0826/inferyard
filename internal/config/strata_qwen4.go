package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	qwen4Arch        = "qwen4exp_q4_lite"
	qwen4GGUFArch    = "qwen4exp"
	qwen4ModelPrefix = "qwen4-35b-a3b-"
)

var qwen4TierTitles = map[string]string{
	"compact":  "Compact",
	"balanced": "Balanced",
	"ultra":    "Ultra",
}

// IsQwen4Payload mirrors config/local_engines/strata_qwen4.py:is_qwen4_payload.
func IsQwen4Payload(payload map[string]any) bool {
	if payload["arch"] == qwen4Arch {
		return true
	}
	if name, ok := payload["model_name"].(string); ok {
		return strings.HasPrefix(strings.ToLower(name), qwen4ModelPrefix)
	}
	return false
}

func qwen4Tier(payload map[string]any) string {
	name, ok := payload["model_name"].(string)
	if !ok {
		return ""
	}
	low := strings.ToLower(name)
	if !strings.HasPrefix(low, qwen4ModelPrefix) {
		return ""
	}
	tier := low[len(qwen4ModelPrefix):]
	if _, valid := qwen4TierTitles[tier]; valid {
		return tier
	}
	return ""
}

// requireQwen4Path checks existence and kind: wantDir < 0 allows either file or dir,
// wantDir == 0 requires regular file, wantDir > 0 requires directory.
func requireQwen4Path(raw string, bases []string, wantDir int) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", newPreparationError("polystrata_config_model_missing")
	}
	resolved := ResolveRef(trimmed, bases)
	if resolved == "" {
		return "", newPreparationError("polystrata_config_model_missing")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", newPreparationError("polystrata_config_model_missing")
	}
	if wantDir > 0 && !info.IsDir() {
		return "", newPreparationError("polystrata_config_model_missing")
	}
	if wantDir == 0 && !info.Mode().IsRegular() {
		return "", newPreparationError("polystrata_config_model_missing")
	}
	return resolved, nil
}

func validateQwen4Experts(payload map[string]any, modelAsset string, metadata map[string]any) error {
	tier := qwen4Tier(payload)
	title, hasTier := qwen4TierTitles[tier]
	expectedName := ""
	if hasTier {
		expectedName = fmt.Sprintf("Qwen4-35B-A3B-%s.strata", title)
	}
	rawExperts := ""
	if metadata != nil {
		if s, ok := metadata["qwen4exp.strata_experts"].(string); ok {
			rawExperts = strings.TrimSpace(s)
		}
	}
	experts := modelAsset
	if rawExperts != "" {
		experts = rawExperts
		if !filepath.IsAbs(experts) {
			experts = filepath.Join(filepath.Dir(modelAsset), experts)
		}
	}
	info, err := os.Stat(experts)
	if !hasTier || filepath.Base(experts) != expectedName || err != nil || !info.Mode().IsRegular() {
		return newPreparationError("polystrata_model_unsupported")
	}
	if metadata != nil {
		if declTier, exists := metadata["qwen4exp.strata_tier"]; exists && declTier != nil {
			s := strings.ToLower(strings.TrimSpace(fmt.Sprint(declTier)))
			if s != tier {
				return newPreparationError("polystrata_model_unsupported")
			}
		}
	}
	return nil
}

func validateQwen4MTPPayload(payload map[string]any, resolved string) error {
	info, err := os.Stat(resolved)
	if err != nil {
		return newPreparationError("polystrata_config_model_missing")
	}
	var target string
	if info.Mode().IsRegular() {
		target = resolved
	} else if info.IsDir() {
		if qwen4Tier(payload) != "" {
			target = filepath.Join(filepath.Dir(resolved), "mtp-q2_0.gguf")
		} else {
			target = filepath.Join(resolved, "dense.bin")
		}
	} else {
		return newPreparationError("polystrata_config_model_missing")
	}
	tInfo, err := os.Stat(target)
	if err != nil || !tInfo.Mode().IsRegular() || tInfo.Size() <= 0 {
		return newPreparationError("polystrata_config_model_missing")
	}
	return nil
}

// ValidateQwen4Assets mirrors config/local_engines/strata_qwen4.py:validate_qwen4_assets.
func ValidateQwen4Assets(payload map[string]any, modelAsset string, bases []string) error {
	args, _ := asSlice(payload["args"])
	qwen4 := IsQwen4Payload(payload)
	suffix := pathSuffixLower(modelAsset, false)
	info, statErr := os.Stat(modelAsset)
	isFile := statErr == nil && info.Mode().IsRegular()

	var metadata map[string]any
	if isFile && suffix == ".gguf" && qwen4 {
		md, err := ReadGGUFMetadata(modelAsset, "qwen4exp.strata_experts", "qwen4exp.strata_tier")
		if err != nil {
			return newPreparationError("invalid_input")
		}
		if md["general.architecture"] != qwen4GGUFArch {
			return newPreparationError("polystrata_gguf_architecture_unsupported")
		}
		metadata = md
	}
	if !qwen4 {
		if suffix == ".strata" {
			return newPreparationError("polystrata_model_unsupported")
		}
		return nil
	}

	if suffix == ".strata" {
		if err := validateQwen4Experts(payload, modelAsset, nil); err != nil {
			return err
		}
	} else if metadata != nil {
		if rawExp, exists := metadata["qwen4exp.strata_experts"]; exists && rawExp != nil && rawExp != "" && rawExp != false && rawExp != int64(0) {
			if err := validateQwen4Experts(payload, modelAsset, metadata); err != nil {
				return err
			}
		}
		dense := ArgValues(args, "--native-dense-gguf")
		packs := ArgValues(args, "--pack")
		if len(dense) == 0 || len(packs) != 1 {
			return newPreparationError("polystrata_config_model_missing")
		}
		for _, raw := range dense {
			if _, err := requireQwen4Path(raw, bases, 0); err != nil {
				return err
			}
		}
		if _, err := requireQwen4Path(packs[0], bases, 1); err != nil {
			return err
		}
	} else {
		return newPreparationError("polystrata_model_unsupported")
	}

	ple := ArgValues(args, "--ple-gguf")
	if len(ple) != 1 {
		return newPreparationError("polystrata_config_model_missing")
	}
	if _, err := requireQwen4Path(ple[0], bases, 0); err != nil {
		return err
	}
	for _, key := range []string{"qwen4_mtp", "qwen4_loop"} {
		raw, exists := payload[key]
		if !exists || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			return newPreparationError("polystrata_config_model_missing")
		}
		resolved, err := requireQwen4Path(s, bases, -1)
		if err != nil {
			return err
		}
		if key == "qwen4_mtp" {
			if err := validateQwen4MTPPayload(payload, resolved); err != nil {
				return err
			}
		}
	}
	return nil
}
