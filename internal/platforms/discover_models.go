package platforms

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

const ModelScanDepth = 4

var (
	// SkipDirectories matches asset_scan.py:SKIP_DIRECTORIES.
	SkipDirectories = map[string]bool{
		"venv":          true,
		"env":           true,
		"node_modules":  true,
		"site-packages": true,
		"__pycache__":   true,
	}

	ggufShardRE = regexp.MustCompile(`(?i)^(.+)-(\d{5})-of-(\d{5})\.gguf$`)

	ggufStringKeys = []string{
		"general.name",
		"general.architecture",
		"tokenizer.chat_template",
		"tokenizer.chat_template.default",
	}
)

// ParseGGUFShardFilename parses *-NNNNN-of-MMMMM.gguf filenames (1-based index, total >= 2).
func ParseGGUFShardFilename(name string) (prefix string, index int, total int, ok bool) {
	m := ggufShardRE.FindStringSubmatch(name)
	if len(m) != 4 {
		return "", 0, 0, false
	}
	idx, err1 := strconv.Atoi(m[2])
	tot, err2 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || tot < 2 || idx < 1 || idx > tot {
		return "", 0, 0, false
	}
	return m[1], idx, tot, true
}

// IsPolystrataAuxiliaryGGUF reports whether path is a PolyStrata MTP draft or pack GGUF.
func IsPolystrataAuxiliaryGGUF(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	parentBase := strings.ToLower(filepath.Base(filepath.Dir(path)))
	if parentBase == "mtp" && strings.HasPrefix(base, "mtp-") {
		return true
	}
	clean := filepath.ToSlash(path)
	rawParts := strings.Split(clean, "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p != "" {
			parts = append(parts, strings.ToLower(p))
		}
	}
	if len(parts) < 3 {
		return false
	}
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "polystrata-data" && i+1 < len(parts)-1 && (parts[i+1] == "mtp" || parts[i+1] == "packs") {
			return true
		}
	}
	return false
}

func safeResolveText(path string) string {
	if resolved, err := evidence.ResolvePath(path); err == nil && resolved != "" {
		return resolved
	}
	if abs, err := evidence.AbsolutePreserveLinks(path); err == nil && abs != "" {
		return abs
	}
	return path
}

func pathStem(p string) string {
	base := filepath.Base(p)
	ext := filepath.Ext(base)
	if ext != "" && len(ext) < len(base) {
		return base[:len(base)-len(ext)]
	}
	return base
}

func parseGGUFMetadataFields(meta map[string]any) (arch any, ctxLen any, fileType any, err error) {
	for _, k := range ggufStringKeys {
		if v, exists := meta[k]; exists && v != nil {
			if _, ok := v.(string); !ok {
				return nil, nil, nil, errors.New("invalid_gguf_metadata_type")
			}
		}
	}
	var archStr string
	if rawArch, ok := meta["general.architecture"].(string); ok {
		archStr = rawArch
		arch = rawArch
	}
	if archStr != "" {
		if rawCtx, exists := meta[archStr+".context_length"]; exists && rawCtx != nil {
			n, ok := strictInt(rawCtx)
			if !ok || n < 1 {
				return nil, nil, nil, errors.New("invalid_gguf_context_length")
			}
			ctxLen = n
		}
	}
	if rawFT, exists := meta["general.file_type"]; exists && rawFT != nil {
		n, ok := strictInt(rawFT)
		if !ok || n < 0 {
			return nil, nil, nil, errors.New("invalid_gguf_file_type")
		}
		fileType = n
	}
	return arch, ctxLen, fileType, nil
}

// InspectGGUFFile inspects one GGUF file without loading tensors, matching asset_scan.py:inspect_gguf_file.
func InspectGGUFFile(path string, fallbackName string) map[string]any {
	resolved := safeResolveText(path)
	fail := func() map[string]any {
		return map[string]any{
			"path":   resolved,
			"status": "unavailable",
			"reason": "invalid_or_unreadable_gguf",
		}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fail()
	}
	meta, err := config.ReadGGUFMetadata(path)
	if err != nil {
		return fail()
	}
	arch, ctxLen, fileType, err := parseGGUFMetadataFields(meta)
	if err != nil {
		return fail()
	}
	var tensorPtr *int64
	if tc, ok := config.ReadGGUFTensorCount(path); ok {
		tensorPtr = &tc
	}
	name := asString(meta["general.name"])
	if name == "" {
		name = fallbackName
	}
	if name == "" {
		name = pathStem(path)
	}
	base := map[string]any{
		"path":           resolved,
		"name":           name,
		"size_bytes":     info.Size(),
		"architecture":   arch,
		"context_length": ctxLen,
		"file_type":      fileType,
	}
	if config.IsAuxiliaryGGUF(path, meta, tensorPtr) ||
		(resolved != path && config.IsAuxiliaryGGUF(resolved, meta, tensorPtr)) {
		base["status"] = "unavailable"
		base["reason"] = "auxiliary_gguf_not_standalone"
		return base
	}
	chatOK := asString(meta["tokenizer.chat_template"]) != "" || asString(meta["tokenizer.chat_template.default"]) != ""
	base["status"] = "available"
	base["chat_template_available"] = chatOK
	return base
}

type ggufShardGroupKey struct {
	dirKey string
	prefix string
	total  int
}

// InspectGGUFEntries inspects GGUF files, collapsing multi-shard sets per directory.
func InspectGGUFEntries(paths []string) []map[string]any {
	standalone := []string{}
	groups := map[ggufShardGroupKey]map[int]string{}
	for _, cand := range paths {
		prefix, idx, total, ok := ParseGGUFShardFilename(filepath.Base(cand))
		if !ok {
			standalone = append(standalone, cand)
			continue
		}
		key := ggufShardGroupKey{
			dirKey: safeResolveText(filepath.Dir(cand)),
			prefix: prefix,
			total:  total,
		}
		if groups[key] == nil {
			groups[key] = map[int]string{}
		}
		groups[key][idx] = cand
	}

	results := make([]map[string]any, 0, len(standalone)+len(groups))
	for _, p := range standalone {
		results = append(results, InspectGGUFFile(p, ""))
	}

	groupKeys := make([]ggufShardGroupKey, 0, len(groups))
	for k := range groups {
		groupKeys = append(groupKeys, k)
	}
	sort.Slice(groupKeys, func(i, j int) bool {
		if groupKeys[i].dirKey != groupKeys[j].dirKey {
			return groupKeys[i].dirKey < groupKeys[j].dirKey
		}
		if groupKeys[i].prefix != groupKeys[j].prefix {
			return groupKeys[i].prefix < groupKeys[j].prefix
		}
		return groupKeys[i].total < groupKeys[j].total
	})

	for _, key := range groupKeys {
		shards := groups[key]
		primaryIdx := 1
		if _, has1 := shards[1]; !has1 {
			primaryIdx = -1
			for idx := range shards {
				if primaryIdx == -1 || idx < primaryIdx {
					primaryIdx = idx
				}
			}
		}
		primary := shards[primaryIdx]
		var totalSize int64
		allReadable := true
		for idx := 1; idx <= key.total; idx++ {
			sp, exists := shards[idx]
			if !exists {
				allReadable = false
				continue
			}
			st, err := os.Stat(sp)
			if err != nil || !st.Mode().IsRegular() {
				allReadable = false
				continue
			}
			totalSize += st.Size()
		}
		if !allReadable || shards[1] == "" || len(shards) != key.total {
			var sizeAny any
			if totalSize > 0 {
				sizeAny = totalSize
			}
			results = append(results, map[string]any{
				"path":       safeResolveText(primary),
				"name":       key.prefix,
				"size_bytes": sizeAny,
				"status":     "unavailable",
				"reason":     "split_gguf_incomplete",
			})
			continue
		}
		info := InspectGGUFFile(primary, key.prefix)
		if asString(info["status"]) == "available" {
			info["size_bytes"] = totalSize
		} else {
			info["name"] = key.prefix
		}
		results = append(results, info)
	}
	return results
}

func walkBoundedGGUFs(ctx context.Context, root string, maxDepth int, found map[string]bool) error {
	if _, err := os.Lstat(root); err != nil {
		return nil
	}
	rootReal, err := evidence.ResolvePathStrict(root)
	if err != nil {
		return nil
	}
	info, err := os.Stat(rootReal)
	if err != nil || !info.IsDir() {
		return nil
	}
	type queueItem struct {
		dir   string
		depth int
	}
	pending := []queueItem{{dir: rootReal, depth: 0}}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		cur := pending[0]
		pending = pending[1:]
		entries, err := os.ReadDir(cur.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			isSymlink := ent.Type()&os.ModeSymlink != 0
			isDir := !isSymlink && ent.IsDir()
			if isDir {
				if cur.depth < maxDepth && !strings.HasPrefix(name, ".") && !SkipDirectories[name] {
					pending = append(pending, queueItem{
						dir:   evidence.JoinRaw(cur.dir, name),
						depth: cur.depth + 1,
					})
				}
				continue
			}
			if strings.HasSuffix(strings.ToLower(name), ".gguf") {
				cand := evidence.JoinRaw(cur.dir, name)
				if !IsPolystrataAuxiliaryGGUF(cand) {
					found[cand] = true
				}
			}
		}
	}
	return nil
}

// DiscoverModels discovers GGUF models from roots (bounded BFS depth 4) or a single modelPath.
func DiscoverModels(ctx context.Context, roots []string, modelPath string) ([]map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if modelPath != "" {
		base := filepath.Base(modelPath)
		if prefix, _, total, ok := ParseGGUFShardFilename(base); ok {
			parent := filepath.Dir(modelPath)
			var matched []string
			if entries, err := os.ReadDir(parent); err == nil {
				suffix := fmt.Sprintf("-of-%05d.gguf", total)
				for _, ent := range entries {
					name := ent.Name()
					p, _, t, pok := ParseGGUFShardFilename(name)
					if pok && p == prefix && t == total && strings.HasSuffix(strings.ToLower(name), suffix) {
						matched = append(matched, evidence.JoinRaw(parent, name))
					}
				}
			}
			sort.Strings(matched)
			if len(matched) == 0 {
				matched = []string{modelPath}
			}
			return InspectGGUFEntries(matched), nil
		}
		return InspectGGUFEntries([]string{modelPath}), nil
	}

	found := map[string]bool{}
	for _, root := range roots {
		if err := walkBoundedGGUFs(ctx, root, ModelScanDepth, found); err != nil {
			return nil, err
		}
	}
	paths := make([]string, 0, len(found))
	for p := range found {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return InspectGGUFEntries(paths), nil
}
