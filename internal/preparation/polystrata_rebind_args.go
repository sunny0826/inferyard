package preparation

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

var rebindPathFlags = map[string]bool{
	"--model":             true,
	"--native":            true,
	"--native-dense-gguf": true,
	"--loop-adapter":      true,
	"--pack":              true,
	"--ple-gguf":          true,
	"--embd-gguf":         true,
	"--draft-model":       true,
	"--mmproj":            true,
}

func isIntText(v string) bool {
	_, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return err == nil
}

func findInstExpertProfile(instRoot, epName string) string {
	var candDirs []string
	if term := config.VersionedTerminal(instRoot); term != "" {
		candDirs = append(candDirs, filepath.Join(term, "data"))
	}
	candDirs = append(candDirs, filepath.Join(instRoot, "terminal", "data"), filepath.Join(instRoot, "data"))
	for _, dir := range candDirs {
		if isSymlinkPath(dir) {
			continue
		}
		cand := filepath.Join(dir, epName)
		if isRegularFile(cand) && !isSymlinkPath(cand) {
			if res, err := evidence.ResolvePathStrict(cand); err == nil {
				return res
			}
		}
	}
	return ""
}

func resolveExpertProfile(rawVal string, ctx rebindCtx, exeRebound bool) (string, bool) {
	trimmed := strings.TrimSpace(rawVal)
	if trimmed == "" {
		return rawVal, false
	}
	resolvedEP := resolveRef(trimmed, ctx.origBases)
	instEP := findInstExpertProfile(ctx.instRoot, pathBaseRaw(trimmed))
	if resolvedEP == "" {
		if instEP != "" {
			return instEP, true
		}
		return rawVal, false
	}
	inKnown := isRelativeTo(resolvedEP, ctx.instRoot) || (ctx.dataDir != "" && isRelativeTo(resolvedEP, ctx.dataDir))
	epParent, _ := splitRawParentBase(resolvedEP)
	if !inKnown && exeRebound && pathBaseRaw(epParent) == "data" && instEP != "" {
		return instEP, true
	}
	return resolvedEP, false
}

func rewriteArgs(rawArgs []any, ctx rebindCtx, exeRebound bool) ([]string, bool) {
	out := make([]string, len(rawArgs))
	for i, item := range rawArgs {
		out[i] = anyToString(item)
	}
	epRebound := false
	for idx := 0; idx < len(out); {
		flag, inlineVal, hasSep := strings.Cut(out[idx], "=")
		var val string
		hasVal := false
		if hasSep {
			val, hasVal = inlineVal, true
		} else if idx+1 < len(out) {
			val, hasVal = out[idx+1], true
		}
		if hasVal {
			var newVal string
			hasNew, consumed := false, false
			if rebindPathFlags[flag] || (flag == "--mtp" && !isIntText(val)) {
				if trimmed := strings.TrimSpace(val); trimmed != "" {
					if res := resolveRef(trimmed, ctx.origBases); res != "" {
						newVal, hasNew = res, true
					}
				}
				consumed = true
			} else if flag == "--expert-profile" {
				resolved, changed := resolveExpertProfile(val, ctx, exeRebound)
				newVal, hasNew = resolved, true
				epRebound = epRebound || changed
				consumed = true
			}
			if consumed {
				if hasNew {
					if hasSep {
						out[idx] = flag + "=" + newVal
					} else {
						out[idx+1] = newVal
					}
				}
				if hasSep {
					idx++
				} else {
					idx += 2
				}
				continue
			}
		}
		idx++
	}
	return out, epRebound
}

func rewriteConfigArgs(payload map[string]any, ctx rebindCtx, exeRebound, includeVision bool) ([]string, bool, bool) {
	var rawArgs []any
	switch x := payload["args"].(type) {
	case []any:
		rawArgs = x
	case []string:
		rawArgs = make([]any, len(x))
		for i, s := range x {
			rawArgs[i] = s
		}
	default:
		return nil, false, false
	}
	rewritten, epRebound := rewriteArgs(rawArgs, ctx, exeRebound)
	if includeVision {
		return rewritten, epRebound, false
	}
	filtered := make([]string, 0, len(rewritten))
	for _, a := range rewritten {
		if a == "--vision" || strings.HasPrefix(a, "--vision=") {
			continue
		}
		filtered = append(filtered, a)
	}
	return filtered, epRebound, len(filtered) != len(rewritten)
}

func effectiveConfigBackend(payload map[string]any, instRoot, targetExe, system string) string {
	if raw, ok := payload["backend"].(string); ok {
		if norm := strings.ToLower(strings.TrimSpace(raw)); norm != "" {
			if norm == "rocm" {
				return "hip"
			}
			return norm
		}
	}
	exeDir, _ := splitRawParentBase(targetExe)
	return readBuildBackend(instRoot, exeDir, system)
}

func checkReboundBackend(payload map[string]any, ctx rebindCtx, targetExe string) error {
	raw, ok := payload["backend"].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	src := strings.ToLower(strings.TrimSpace(raw))
	if src == "rocm" {
		src = "hip"
	}
	expected := "metal"
	if ctx.system != "Darwin" {
		exeDir, _ := splitRawParentBase(targetExe)
		expected = readBuildBackend(ctx.instRoot, exeDir, ctx.system)
	}
	if expected != "" && src != expected {
		return provisioning.NewPrepError("polystrata_backend_unsupported", 2, nil)
	}
	return nil
}

func rebindLibDirs(payload map[string]any, discovered []string, instRoot string) []string {
	result := append([]string(nil), discovered...)
	seen := make(map[string]bool, len(result))
	for _, s := range result {
		seen[s] = true
	}
	origCheckout := ""
	if rawCwd, ok := payload["cwd"].(string); ok && strings.TrimSpace(rawCwd) != "" && filepath.IsAbs(strings.TrimSpace(rawCwd)) {
		origCheckout = strings.TrimSpace(rawCwd)
	} else if rawExe, ok := payload["exe"].(string); ok && filepath.IsAbs(strings.TrimSpace(rawExe)) {
		p1, _ := splitRawParentBase(strings.TrimSpace(rawExe))
		origCheckout, _ = splitRawParentBase(p1)
	}
	var entries []string
	switch x := payload["lib_dirs"].(type) {
	case []string:
		entries = x
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok {
				entries = append(entries, s)
			}
		}
	}
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || !isRealDir(trimmed) {
			continue
		}
		res, err := evidence.ResolvePathStrict(trimmed)
		if err != nil {
			continue
		}
		if origCheckout != "" && origCheckout != instRoot {
			if isRelativeTo(trimmed, origCheckout) {
				continue
			}
			if _, statErr := os.Stat(origCheckout); statErr == nil {
				if origRes, rErr := evidence.ResolvePath(origCheckout); rErr == nil && isRelativeTo(res, origRes) {
					continue
				}
			}
		}
		if !seen[res] {
			seen[res] = true
			result = append(result, res)
		}
	}
	return result
}

func cwdOutsideInstall(payload map[string]any, instRoot string) bool {
	rawCwd, ok := payload["cwd"].(string)
	if !ok || strings.TrimSpace(rawCwd) == "" {
		return false
	}
	cwdP := strings.TrimSpace(rawCwd)
	if !isRealDir(cwdP) {
		return true
	}
	res, err := evidence.ResolvePathStrict(cwdP)
	if err != nil {
		return true
	}
	return !isRelativeTo(res, instRoot)
}

func hasNonEmptyLibDirs(payload map[string]any) bool {
	switch x := payload["lib_dirs"].(type) {
	case []string:
		return len(x) > 0
	case []any:
		return len(x) > 0
	default:
		return false
	}
}
