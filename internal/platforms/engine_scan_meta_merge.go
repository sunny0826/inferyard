package platforms

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"inferyard/internal/evidence"
)

func scanEngineRoot(
	ctx context.Context,
	root string,
	seenPaths map[string]bool,
	engines *[]map[string]any,
	engineSizes map[string]int64,
	includeEngineMeta bool,
	deletableRoots []string,
) (int64, error) {
	var usage int64
	counted := map[string]bool{}
	err := walkBounded(ctx, root, EngineScanDepth, func(w walkedDir) error {
		allowed := []string{w.rootReal}
		for _, ent := range w.files {
			if !EngineBinaryNames[strings.ToLower(ent.Name())] {
				continue
			}
			entryPath := evidence.JoinRaw(w.currentDir, ent.Name())
			resolved, ok := resolveControlledFile(entryPath, allowed)
			if !ok {
				continue
			}
			st, err := os.Stat(resolved)
			if err != nil || !st.Mode().IsRegular() || !isExecutableMode(st.Mode()) {
				continue
			}
			binaryPath := safeResolveText(resolved)
			if !seenPaths[binaryPath] {
				seenPaths[binaryPath] = true
				engineSizes[binaryPath] = st.Size()
				receipt := findBinaryReceipt(entryPath, resolved, w.rootReal)
				item := map[string]any{
					"path":        binaryPath,
					"receipt":     receipt,
					"modified_ns": st.ModTime().UnixNano(),
				}
				if includeEngineMeta {
					for k, v := range extractBinaryEngineMeta(resolved, entryPath, asString(receipt), deletableRoots) {
						item[k] = v
					}
				}
				*engines = append(*engines, item)
			}
			if !counted[binaryPath] {
				counted[binaryPath] = true
				usage += engineSizes[binaryPath]
			}
		}
		return nil
	})
	return usage, err
}

type loadedInstallation struct {
	resolved    string
	childReal   string
	exeResolved string
	meta        map[string]any
	lstat       fs.FileInfo
}

func loadValidInstallation(child, rootReal string) (*loadedInstallation, bool) {
	if !isDirNoSymlink(child) {
		return nil, false
	}
	inst := evidence.JoinRaw(child, "installation.json")
	lstat, err := os.Lstat(inst)
	if err != nil || !lstat.Mode().IsRegular() {
		return nil, false
	}
	resolved, err := evidence.ResolvePathStrict(inst)
	if err != nil || !isPathRelativeTo(resolved, rootReal) {
		return nil, false
	}
	meta := readJSONDictFile(resolved, true)
	if len(meta) == 0 {
		return nil, false
	}
	if _, ok := meta["family"].(string); !ok {
		return nil, false
	}
	exe, ok := meta["executable"].(string)
	if !ok || strings.TrimSpace(exe) == "" {
		return nil, false
	}
	if !filepath.IsAbs(exe) || hasDotDotSegment(exe) {
		return nil, false
	}
	childReal, err := evidence.ResolvePathStrict(child)
	if err != nil {
		return nil, false
	}
	exeParentReal, err := evidence.ResolvePathStrict(filepath.Dir(exe))
	if err != nil || !isPathRelativeTo(exeParentReal, childReal) {
		return nil, false
	}
	exeResolved, err := evidence.ResolvePathStrict(exe)
	if err != nil {
		return nil, false
	}
	exeStat, err := os.Stat(exeResolved)
	if err != nil || !exeStat.Mode().IsRegular() || !isExecutableMode(exeStat.Mode()) {
		return nil, false
	}
	return &loadedInstallation{
		resolved:    resolved,
		childReal:   childReal,
		exeResolved: exeResolved,
		meta:        meta,
		lstat:       lstat,
	}, true
}

func enrichExistingEngine(existing map[string]any, loaded *loadedInstallation, deletableRoots []string) {
	instMeta := extractInstallationEngineMeta(loaded.resolved, loaded.meta, deletableRoots)
	if existing["receipt"] == nil {
		existing["receipt"] = loaded.resolved
	}
	explicitFamily := strings.TrimSpace(firstTruthyStr(loaded.meta["family"]))
	if explicitFamily != "" {
		existing["family"] = explicitFamily
	} else if asString(existing["family"]) == "" && asString(instMeta["family"]) != "" {
		existing["family"] = instMeta["family"]
	}
	familyForVenv := explicitFamily
	if familyForVenv == "" {
		familyForVenv = asString(existing["family"])
	}
	strongVer := readVenvPackageVersion(evidence.JoinRaw(loaded.childReal, "venv"), familyForVenv)
	if strongVer == "" {
		strongVer = strings.TrimSpace(firstTruthyStr(loaded.meta["version"]))
	}
	if strongVer != "" {
		existing["version"] = strongVer
		variant := ExtractVariantFromText(asString(existing["distribution"]))
		if variant == "" {
			variant = ExtractVariantFromText(asString(instMeta["distribution"]))
		}
		if dist := ComposeDistribution(strongVer, variant); dist != "" {
			existing["distribution"] = dist
		}
	} else {
		for _, key := range []string{"version", "distribution"} {
			if asString(existing[key]) == "" && asString(instMeta[key]) != "" {
				existing[key] = instMeta[key]
			}
		}
	}
	if managed, _ := instMeta["managed"].(bool); managed {
		existing["managed"] = true
	}
	curManaged, _ := existing["managed"].(bool)
	existing["deletable"] = curManaged && isPathWithinRoots(loaded.exeResolved, deletableRoots)
}

func mergeManagedEngineInstallations(
	ctx context.Context,
	scan map[string]any,
	engineRoots []string,
	includeEngineMeta bool,
	deletableRoots []string,
) error {
	engines := asMapSlice(scan["engines"])
	if engines == nil {
		engines = []map[string]any{}
	}
	existingByPath := make(map[string]map[string]any, len(engines))
	seenPaths := make(map[string]bool, len(engines))
	for _, item := range engines {
		if p := asString(item["path"]); p != "" {
			existingByPath[p] = item
			seenPaths[p] = true
		}
	}

	for _, root := range engineRoots {
		if err := ctx.Err(); err != nil {
			return err
		}
		rootReal, err := evidence.ResolvePathStrict(root)
		if err != nil || !isDirFollow(rootReal) {
			continue
		}
		entries, err := os.ReadDir(rootReal)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			loaded, ok := loadValidInstallation(evidence.JoinRaw(rootReal, ent.Name()), rootReal)
			if !ok {
				continue
			}
			if existing, exists := existingByPath[loaded.exeResolved]; exists {
				if includeEngineMeta {
					enrichExistingEngine(existing, loaded, deletableRoots)
				}
				continue
			}
			if !seenPaths[loaded.resolved] {
				seenPaths[loaded.resolved] = true
				entry := map[string]any{
					"path":        loaded.resolved,
					"receipt":     loaded.resolved,
					"modified_ns": loaded.lstat.ModTime().UnixNano(),
				}
				if includeEngineMeta {
					for k, v := range extractInstallationEngineMeta(loaded.resolved, loaded.meta, deletableRoots) {
						entry[k] = v
					}
				}
				engines = append(engines, entry)
			}
		}
	}
	sortEngines(engines)
	scan["engines"] = engines
	return nil
}

func sortEngines(engines []map[string]any) {
	sort.Slice(engines, func(i, j int) bool {
		mi := asInt64Default(engines[i]["modified_ns"], 0)
		mj := asInt64Default(engines[j]["modified_ns"], 0)
		if mi != mj {
			return mi > mj
		}
		return asString(engines[i]["path"]) < asString(engines[j]["path"])
	})
}
