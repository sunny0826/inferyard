package provisioning

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/platforms"
)

var psFamTagPrefixes = map[string]string{"qwen36-strata": "qwen36s", "kolibri": "kolibri1", "deepseek": "dsv4"}

func psMatchingCatalogModels(family, model, system, backend string) []map[string]any {
	if family == "" && model == "" {
		return nil
	}
	cat, err := platforms.LoadStarterCatalog()
	if err != nil || cat == nil {
		return nil
	}
	rawModels, _ := cat["polystrata_models"].([]map[string]any)
	famNorm, sizeNorm := strings.ToLower(strings.TrimSpace(family)), strings.ToLower(strings.TrimSpace(model))
	var matches []map[string]any
	for _, e := range rawModels {
		f, _ := e["family"].(string)
		s, _ := e["size"].(string)
		if (famNorm == "" || strings.ToLower(f) == famNorm) && (sizeNorm == "" || strings.ToLower(s) == sizeNorm) {
			matches = append(matches, e)
		}
	}
	if len(matches) > 0 && system != "" {
		var sysM []map[string]any
		for _, e := range matches {
			if pm, ok := e["platforms"].(map[string]any); ok {
				if _, exists := pm[system]; exists {
					sysM = append(sysM, e)
				}
			}
		}
		if len(sysM) > 0 {
			matches = sysM
			if backend == "cuda" || backend == "hip" || backend == "metal" {
				var bkM []map[string]any
				for _, e := range matches {
					if pm, ok := e["platforms"].(map[string]any); ok {
						if list, ok := pm[system].([]string); ok {
							for _, b := range list {
								if b == backend {
									bkM = append(bkM, e)
									break
								}
							}
						}
					}
				}
				if len(bkM) > 0 {
					matches = bkM
				}
			}
		}
	}
	return matches
}

func psExistingResumeModelBytes(dataDir, family, model string, entry map[string]any) int64 {
	modelsRoot := filepath.Join(dataDir, "models")
	if family == "" || model == "" || !psIsDirPath(modelsRoot) || psIsLinkedPath(modelsRoot) {
		return 0
	}
	expected := map[string]bool{}
	if gs, ok := entry["gguf_sources"].(map[string]any); ok {
		for _, k := range []string{"filename", "draft_filename"} {
			if s, ok := gs[k].(string); ok && s != "" {
				expected[strings.ToLower(filepath.Base(s))] = true
			}
		}
	}
	famTok, sizeTok := strings.ToLower(strings.TrimSpace(family)), strings.ToLower(strings.TrimSpace(model))
	expectedTag := sizeTok
	if famTok != "qwen" {
		expectedTag = firstNonEmpty(psFamTagPrefixes[famTok], famTok) + "-" + sizeTok
	}
	var total int64
	for stack := []string{modelsRoot}; len(stack) > 0; {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		ents, err := os.ReadDir(cur)
		if err != nil {
			continue
		}
		for _, item := range ents {
			if item.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(cur, item.Name())
			if item.IsDir() {
				stack = append(stack, full)
				continue
			}
			low := strings.ToLower(item.Name())
			if !strings.HasSuffix(low, ".part") && !strings.HasSuffix(low, ".gguf") {
				continue
			}
			baseName := strings.TrimSuffix(low, ".part")
			rel, _ := filepath.Rel(modelsRoot, cur)
			topDir := ""
			if rel != "" && rel != "." {
				topDir = strings.ToLower(strings.SplitN(filepath.ToSlash(rel), "/", 2)[0])
			}
			matched := expected[baseName]
			if len(expected) == 0 {
				matched = topDir == expectedTag && (famTok != "qwen" || !strings.HasPrefix(baseName, "swift-"))
			}
			if matched {
				if info, iErr := item.Info(); iErr == nil {
					total += info.Size()
				}
			}
		}
	}
	return total
}

func psEstimateModelDiskBytes(system, backend, family, model, ggufPath string, resume bool, dataDir string, avx512 *bool) (int64, bool) {
	matches := psMatchingCatalogModels(family, model, system, backend)
	if len(matches) == 0 {
		if ggufPath != "" {
			return platforms.GGUFWorkDiskBytes, true
		}
		cat, _ := platforms.LoadStarterCatalog()
		all, _ := cat["polystrata_models"].([]map[string]any)
		var pool []map[string]any
		for _, e := range all {
			if pm, ok := e["platforms"].(map[string]any); ok {
				if _, exists := pm[system]; exists {
					pool = append(pool, e)
				}
			}
		}
		if len(pool) == 0 {
			pool = all
		}
		if len(pool) == 0 {
			return 24 * platforms.GIB, false
		}
		wantMax := family == "" && model == ""
		best := platforms.PolystrataModelDiskBytes(pool[0], system, false, avx512)
		for _, e := range pool[1:] {
			v := platforms.PolystrataModelDiskBytes(e, system, false, avx512)
			if (wantMax && v > best) || (!wantMax && v < best) {
				best = v
			}
		}
		return best, false
	}
	bestEntry, base := matches[0], platforms.PolystrataModelDiskBytes(matches[0], system, ggufPath != "", avx512)
	for _, e := range matches[1:] {
		if v := platforms.PolystrataModelDiskBytes(e, system, ggufPath != "", avx512); v < base {
			base, bestEntry = v, e
		}
	}
	exact := ggufPath != "" || (family != "" && model != "")
	if ggufPath == "" && (resume || (psIsDirPath(dataDir) && !psIsLinkedPath(dataDir))) {
		dl, _ := psAsNonNegInt(bestEntry["download_bytes"])
		var draft int64
		if gs, ok := bestEntry["gguf_sources"].(map[string]any); ok {
			draft, _ = psAsNonNegInt(gs["draft_bytes"])
		}
		already := min(dl+draft, psExistingResumeModelBytes(dataDir, family, model, bestEntry))
		if already > 0 || resume {
			return max(platforms.GGUFWorkDiskBytes, base-already), exact
		}
	}
	return base, exact
}

func psValidateGGUFPath(p string) []map[string]any {
	info, err := os.Stat(p)
	if err != nil {
		return []map[string]any{psMakeBlocker("polystrata_gguf_path_missing", "The provided --gguf-path does not exist.", "", nil)}
	}
	if info.Mode().IsRegular() {
		if strings.EqualFold(filepath.Ext(p), ".gguf") {
			return nil
		}
		return []map[string]any{psMakeBlocker("polystrata_gguf_path_invalid", "--gguf-path file must end with .gguf.", "", nil)}
	}
	if info.IsDir() {
		if ents, err := os.ReadDir(p); err == nil {
			for _, e := range ents {
				if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
					return nil
				}
			}
		}
		return []map[string]any{psMakeBlocker("polystrata_gguf_path_invalid", "--gguf-path directory does not contain any .gguf files.", "", nil)}
	}
	return []map[string]any{psMakeBlocker("polystrata_gguf_path_invalid", "--gguf-path must be a .gguf file or directory of .gguf shards.", "", nil)}
}

func psResolveMacOSGGUFChoice(ggufPath, family, model string) (string, string, []map[string]any) {
	fileNames := map[string]bool{}
	isFile := psIsRegularFilePath(ggufPath)
	if isFile {
		fileNames[strings.ToLower(filepath.Base(ggufPath))] = true
	} else if ents, err := os.ReadDir(ggufPath); err == nil {
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
				fileNames[strings.ToLower(e.Name())] = true
			}
		}
	}
	cat, _ := platforms.LoadStarterCatalog()
	catModels, _ := cat["polystrata_models"].([]map[string]any)
	mkErr := func(msg string) (string, string, []map[string]any) {
		return family, model, []map[string]any{psMakeBlocker("polystrata_gguf_unmatched_model", msg, "", nil)}
	}
	if family != "" && model != "" {
		if matches := psMatchingCatalogModels(family, model, "", ""); len(matches) > 0 {
			entry := matches[0]
			pm, _ := entry["platforms"].(map[string]any)
			if _, ok := pm["Darwin"]; !ok {
				return mkErr(fmt.Sprintf("Model %s/%s is not supported on macOS Metal.", family, model))
			}
			gs, _ := entry["gguf_sources"].(map[string]any)
			expName, _ := gs["filename"].(string)
			if expName != "" && !fileNames[strings.ToLower(expName)] {
				return mkErr(fmt.Sprintf("Expected GGUF '%s' for %s/%s was not found at --gguf-path.", expName, family, model))
			}
			if expName == "" && isFile {
				otherKnown := map[string]bool{}
				for _, item := range catModels {
					if g, ok := item["gguf_sources"].(map[string]any); ok {
						if fn, ok := g["filename"].(string); ok && fn != "" {
							otherKnown[strings.ToLower(fn)] = true
						}
					}
				}
				low := strings.ToLower(filepath.Base(ggufPath))
				if otherKnown[low] || !strings.Contains(low, strings.ToLower(strings.TrimSpace(model))) {
					return mkErr(fmt.Sprintf("File '%s' does not match %s/%s expected shards.", filepath.Base(ggufPath), family, model))
				}
			}
		}
		return family, model, nil
	}
	var inferred []map[string]any
	for _, e := range catModels {
		pm, _ := e["platforms"].(map[string]any)
		if _, ok := pm["Darwin"]; !ok {
			continue
		}
		gs, _ := e["gguf_sources"].(map[string]any)
		expName, _ := gs["filename"].(string)
		f, _ := e["family"].(string)
		s, _ := e["size"].(string)
		if expName != "" && fileNames[strings.ToLower(expName)] &&
			(family == "" || strings.EqualFold(f, family)) && (model == "" || strings.EqualFold(s, model)) {
			inferred = append(inferred, e)
		}
	}
	if len(inferred) == 1 {
		f, _ := inferred[0]["family"].(string)
		s, _ := inferred[0]["size"].(string)
		return f, s, nil
	}
	return mkErr("Could not uniquely match --gguf-path to a macOS PolyStrata model; specify --family and --model matching the GGUF file.")
}
