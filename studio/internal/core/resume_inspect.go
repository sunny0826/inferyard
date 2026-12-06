package core

import (
	"inferyard/studio/internal/evidence"
	"os"
	"path/filepath"
	"strings"
)

func (s *Service) inspectRunForResume(u UserSettings, path string) (RunSummary, *ApiError) {
	results := s.resultsRoot(u)
	if results == nil {
		return RunSummary{}, Conflict("settings_incomplete")
	}
	if _, e := os.Stat(*results); e != nil {
		if os.IsNotExist(e) {
			return RunSummary{}, Err("not_found")
		}
		return RunSummary{}, Err("internal_error")
	}
	scanRoot, resolveErr := canonical(*results)
	if resolveErr != nil {
		return RunSummary{}, Err("internal_error")
	}
	host := s.hostStatePath
	if host == "" {
		var e error
		host, e = evidence.HostStatePath()
		if e != nil {
			return RunSummary{}, Err("internal_error")
		}
	}
	dirtyRunID, dirtyErr := readHostDirtyRunID(host)
	if dirtyErr != nil {
		return RunSummary{}, Err("internal_error")
	}

	rel, relErr := filepath.Rel(scanRoot, path)
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return RunSummary{}, Err("not_found")
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur := scanRoot
	batchDir := ""
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if err != nil && !os.IsNotExist(err) {
				return RunSummary{}, Err("internal_error")
			}
			return RunSummary{}, Err("not_found")
		}
		isLeaf := i == len(parts)-1
		if batchDir == "" && !isLeaf {
			if _, err := os.Lstat(filepath.Join(cur, "inputs.json")); !os.IsNotExist(err) {
				return RunSummary{}, Err("not_found")
			}
			if _, err := os.Lstat(filepath.Join(cur, "batch.json")); !os.IsNotExist(err) {
				if _, err := evidence.ReadRegularJSONObject(filepath.Join(cur, "batch.json")); err != nil {
					return RunSummary{}, Err("not_found")
				}
				if i+1 >= len(parts) || parts[i+1] != "runs" {
					return RunSummary{}, Err("not_found")
				}
				batchDir = cur
			}
		}
	}

	if batchDir == "" {
		entry, ok := s.scanRunCached(path, "")
		if !ok || entry.isContextSpeed {
			return RunSummary{}, Err("not_found")
		}
		v := entry.baseSummary
		dirty := dirtyRunID != "" && entry.id == dirtyRunID
		v.Status = evidence.RunStatus(v.Sealed, str(v.Completeness), str(v.StopReason), dirty)
		return v, nil
	}

	if evidence.IsContextSpeedBatch(batchDir) {
		return RunSummary{}, Err("not_found")
	}
	var batchRuns []cachedRunScan
	var walkBatch func(string)
	walkBatch = func(dir string) {
		info, err := os.Lstat(dir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, "inputs.json")); !os.IsNotExist(err) {
			if entry, ok := s.scanRunCached(dir, batchDir); ok {
				batchRuns = append(batchRuns, entry)
			}
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, "batch.json")); !os.IsNotExist(err) {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() {
				walkBatch(filepath.Join(dir, entry.Name()))
			}
		}
	}
	walkBatch(filepath.Join(batchDir, "runs"))

	summaries := make([]RunSummary, 0, len(batchRuns))
	validRuns := make([]cachedRunScan, 0, len(batchRuns))
	for _, r := range batchRuns {
		if r.isContextSpeed {
			continue
		}
		v := r.baseSummary
		dirty := dirtyRunID != "" && r.id == dirtyRunID
		v.Status = evidence.RunStatus(v.Sealed, str(v.Completeness), str(v.StopReason), dirty)
		summaries = append(summaries, v)
		validRuns = append(validRuns, r)
	}
	markResumableCached(summaries, validRuns)
	for _, r := range summaries {
		if r.Path == path {
			return r, nil
		}
	}
	return RunSummary{}, Err("not_found")
}
