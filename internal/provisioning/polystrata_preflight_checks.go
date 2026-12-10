package provisioning

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

var (
	psURLEnvVars = []string{"STRATA_ROCM_INDEX", "STRATA_PREBUILT_URL", "HF_ENDPOINT", "STRATA_MODELSCOPE_ENDPOINT"}
	psDataItems  = []string{"models", "packs", "mtp"}
)

func psMakeBlocker(code, message, fixCmd string, extra map[string]any) map[string]any {
	b := map[string]any{"code": code, "message": message}
	for k, v := range extra {
		b[k] = v
	}
	if fixCmd == "" {
		b["fix_command"] = nil
	} else {
		b["fix_command"] = fixCmd
	}
	return b
}

func psDiskBlocker(free, required int64, message string) map[string]any {
	return psMakeBlocker("polystrata_disk_insufficient", message, "", map[string]any{
		"required_bytes": required, "free_bytes": free,
	})
}

func psRaisePreflightBlockers(blockers []map[string]any) error {
	if len(blockers) == 0 {
		return nil
	}
	primary, _ := blockers[0]["code"].(string)
	return NewPrepError(primary, 2, map[string]any{
		"stage": "preflight", "failure_stage": "preflight", "failure_cause": primary, "blockers": blockers,
	})
}

func psExistingAncestor(p string) string {
	cur, err := evidence.AbsolutePreserveLinks(p)
	if err != nil {
		cur = p
	}
	cur = filepath.Clean(cur)
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func psDiskFreeBytes(p string, fn func(string) (int64, error)) (int64, bool) {
	anc := psExistingAncestor(p)
	if anc == "" {
		return 0, false
	}
	if fn == nil {
		fn = platforms.DiskFreeBytes
	}
	free, err := fn(anc)
	if err != nil {
		return 0, false
	}
	return free, true
}

func psDiskFreeAndDev(p string, fn func(string) (int64, error)) (*int64, *uint64) {
	anc := psExistingAncestor(p)
	if anc == "" {
		return nil, nil
	}
	if fn == nil {
		fn = platforms.DiskFreeBytes
	}
	var freePtr *int64
	if free, err := fn(anc); err == nil {
		freePtr = &free
	}
	var devPtr *uint64
	if dev, ok := psStatDeviceID(anc); ok {
		devPtr = &dev
	}
	return freePtr, devPtr
}

func psCheckCredentialedEnvURLs(env map[string]string) []map[string]any {
	for _, key := range psURLEnvVars {
		val := env[key]
		if idx := strings.Index(val, "://"); idx >= 0 {
			rest := val[idx+3:]
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				rest = rest[:slash]
			}
			if strings.Contains(rest, "@") {
				return []map[string]any{psMakeBlocker("polystrata_credentialed_env_url",
					fmt.Sprintf("Environment variable %s contains embedded URL credentials, which upstream setup.py could log or persist to disk.", key),
					"", nil)}
			}
		}
	}
	return nil
}

func psCheckResumeSavedDataDir(outDir, dataDir string) []map[string]any {
	destNorm, _ := evidence.ResolvePath(dataDir)
	for _, rel := range []string{
		filepath.Join(ConfigDirName, "polystrata", "settings.json"),
		filepath.Join(ConfigDirName, "PolyStrata", "settings.json"),
	} {
		sf := filepath.Join(outDir, rel)
		if !psIsRegularNonSymlink(sf) {
			continue
		}
		raw, err := os.ReadFile(sf)
		if err != nil {
			continue
		}
		val, err := canonicaljson.ParseStrict(raw)
		if err != nil {
			continue
		}
		m, ok := val.(map[string]any)
		if !ok {
			continue
		}
		if prev, ok := m["data_dir"].(string); ok && strings.TrimSpace(prev) != "" {
			if exp, err := expandUserPath(prev); err == nil {
				if prevNorm, err := evidence.ResolvePath(exp); err == nil && prevNorm != destNorm {
					return []map[string]any{psMakeBlocker("polystrata_data_dir_mismatch",
						"Cannot change --data-dir when resuming an existing PolyStrata installation; reuse the original --data-dir.", "", nil)}
				}
			}
		}
	}
	return nil
}

func psHasPolystrataData(folder string) bool {
	for _, item := range psDataItems {
		sub := filepath.Join(folder, item)
		if psIsDirPath(sub) && !psIsLinkedPath(sub) {
			if entries, err := os.ReadDir(sub); err == nil && len(entries) > 0 {
				return true
			}
		}
	}
	return false
}

func psDetectSiblingMigrationRisk(outDir, dataDir string) []map[string]any {
	if saved := psCheckResumeSavedDataDir(outDir, dataDir); len(saved) > 0 {
		return saved
	}
	destAnc := psExistingAncestor(dataDir)
	if destAnc == "" {
		return nil
	}
	destDev, ok := psStatDeviceID(destAnc)
	if !ok {
		return nil
	}
	outNorm, _ := evidence.ResolvePath(outDir)
	destNorm, _ := evidence.ResolvePath(dataDir)
	p1 := filepath.Dir(outDir)
	bases := []string{p1}
	if p2 := filepath.Dir(p1); p2 != p1 {
		bases = append(bases, p2)
	}
	var cands []string
	for _, base := range bases {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(strings.ToLower(e.Name()), "polystrata") {
				continue
			}
			child := filepath.Join(base, e.Name())
			cands = append(cands, child)
			if subs, sErr := os.ReadDir(child); sErr == nil {
				for _, s := range subs {
					if s.IsDir() && strings.HasPrefix(strings.ToLower(s.Name()), "polystrata") {
						cands = append(cands, filepath.Join(child, s.Name()))
					}
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, cand := range cands {
		res, err := evidence.ResolvePathStrict(cand)
		if err != nil || res == outNorm || seen[res] {
			continue
		}
		if !psIsRegularFilePath(filepath.Join(res, "setup.py")) && !psIsRegularFilePath(filepath.Join(res, "terminal", "setup.py")) {
			continue
		}
		seen[res] = true
		for _, checkDir := range []string{res, filepath.Join(res, "PolyStrata-data")} {
			cn, _ := evidence.ResolvePath(checkDir)
			if cn == destNorm || !psIsDirPath(checkDir) {
				continue
			}
			if dev, ok := psStatDeviceID(checkDir); ok && dev == destDev && psHasPolystrataData(checkDir) {
				return []map[string]any{psMakeBlocker("polystrata_sibling_migration_risk",
					"Another PolyStrata installation with local model data exists in an adjacent directory; upstream setup.py would migrate its files. Place --out under a dedicated parent directory.",
					"", nil)}
			}
		}
	}
	return nil
}
