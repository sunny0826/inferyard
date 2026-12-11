package platforms

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

const (
	// EngineFitModelAssetsDefinition is the versioned directory asset selection algorithm.
	EngineFitModelAssetsDefinition = "model-assets.v3"
	// EngineFitSampledHashThreshold is the file size threshold above which sampled hashing applies.
	EngineFitSampledHashThreshold int64 = 4 * 1024 * 1024
	// EngineFitSampledChunkBytes is the size of each sampled chunk for large files.
	EngineFitSampledChunkBytes int64 = 1024 * 1024
)

type efFileStamp struct {
	Dev      uint64
	InoHi    uint64
	InoLo    uint64
	Mode     uint32
	Size     int64
	MtimeNS  int64
	CtimeNS  int64
	CreateNS int64
	IsReg    bool
	IsDir    bool
}

type efStampPair struct {
	link   efFileStamp
	target efFileStamp
}

// EngineFitBoundedStreamSHA256 computes a full SHA-256 for files <= 4 MiB or a deterministic
// sampled SHA-256 (head, middle, tail 1 MiB chunks) matching platforms/engine_fit.py.
func EngineFitBoundedStreamSHA256(r io.ReadSeeker, size int64) (string, error) {
	if size <= EngineFitSampledHashThreshold {
		h := sha256.New()
		if _, err := io.Copy(h, r); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	h := sha256.New()
	_, _ = h.Write([]byte("inferyard-sampled-sha256.v1\x00"))
	var sizeBuf [8]byte
	binary.LittleEndian.PutUint64(sizeBuf[:], uint64(size))
	_, _ = h.Write(sizeBuf[:])
	offsets := [3]int64{
		0,
		max(int64(0), size/2-EngineFitSampledChunkBytes/2),
		max(int64(0), size-EngineFitSampledChunkBytes),
	}
	chunk := make([]byte, EngineFitSampledChunkBytes)
	for _, off := range offsets {
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			return "", err
		}
		n, err := io.ReadFull(r, chunk)
		if err != nil || int64(n) != EngineFitSampledChunkBytes {
			return "", preflightErr("engine_fit_file_changed")
		}
		_, _ = h.Write(chunk)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// EngineFitStableFileDigest hashes a regular file while verifying its metadata stamp does not
// change before, during, or after reading, matching platforms/engine_fit.py:stable_file_digest.
func EngineFitStableFileDigest(targetPath string) (string, int64, error) {
	return engineFitStableFileDigestPlatform(targetPath)
}

// EngineFitModelManifest records a stable directory stat snapshot without reading weights,
// matching platforms/engine_fit.py:model_manifest.
func EngineFitModelManifest(targetPath string, definition string) (map[string]any, error) {
	if targetPath == "" || strings.ContainsRune(targetPath, 0) {
		return nil, preflightErr("engine_fit_model_unreadable")
	}
	root, err := evidence.ResolvePathStrict(targetPath)
	if err != nil {
		return nil, preflightErr("engine_fit_model_unreadable")
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, preflightErr("engine_fit_model_unreadable")
	}
	if !st.IsDir() {
		return nil, preflightErr("engine_fit_model_directory_required")
	}
	var before, after map[string]efStampPair
	if definition != "" {
		if definition != EngineFitModelAssetsDefinition {
			return nil, preflightErr("engine_fit_model_definition_unknown")
		}
		before, err = efAssetInventory(root, nil)
	} else {
		before, err = efLegacyInventory(root)
	}
	if err != nil {
		return nil, wrapModelManifestErr(err)
	}
	keys := make([]string, 0, len(before))
	for rel := range before {
		keys = append(keys, rel)
	}
	sort.Strings(keys)
	files := make([]map[string]any, 0, len(keys))
	for _, rel := range keys {
		pair := before[rel]
		if pair.target.IsReg {
			files = append(files, map[string]any{
				"path":     rel,
				"size":     pair.target.Size,
				"mtime_ns": pair.target.MtimeNS,
			})
		}
	}
	if len(files) == 0 {
		return nil, preflightErr("engine_fit_model_directory_empty")
	}
	if definition != "" {
		after, err = efAssetInventory(root, keys)
	} else {
		after, err = efLegacyInventory(root)
	}
	if err != nil {
		return nil, wrapModelManifestErr(err)
	}
	if !efStampMapEqual(before, after) {
		return nil, preflightErr("engine_fit_model_changed_during_stat")
	}
	out := map[string]any{"path": root, "files": files}
	if definition != "" {
		out["definition"] = definition
	}
	return out, nil
}

// EngineFitModelAssetManifest builds a modern directory or GGUF model asset manifest,
// matching platforms/model_asset_manifest.py:model_asset_manifest.
func EngineFitModelAssetManifest(targetPath string, definition string, explicitDef bool) (map[string]any, error) {
	if targetPath == "" || strings.ContainsRune(targetPath, 0) {
		return nil, preflightErr("engine_fit_model_unreadable")
	}
	if info, err := os.Stat(targetPath); err == nil && info.IsDir() {
		if explicitDef && definition == "" {
			return nil, &evidence.UnsupportedFormatError{
				Artifact:        "model-assets",
				SavedVersion:    "unversioned",
				SupportedLabels: []string{EngineFitModelAssetsDefinition},
				Message:         "unsupported_format",
			}
		}
		if !explicitDef {
			definition = EngineFitModelAssetsDefinition
		}
		if definition != EngineFitModelAssetsDefinition {
			return nil, &evidence.UnsupportedFormatError{
				Artifact:        "model-assets",
				SavedVersion:    definition,
				SupportedLabels: []string{EngineFitModelAssetsDefinition},
				Message:         "unsupported_format",
			}
		}
		doc, err := EngineFitModelManifest(targetPath, definition)
		if err != nil {
			return nil, err
		}
		doc["kind"] = "directory"
		return doc, nil
	}
	root, entry, count, index, err := efSingleGGUFEntry(targetPath, nil, nil)
	if err != nil {
		return nil, wrapModelManifestErr(err)
	}
	if (index != nil && *index != 0) || (count != nil && *count < 1) {
		return nil, preflightErr("engine_fit_split_gguf_unsupported")
	}
	var entries []map[string]any
	if count != nil && *count != 1 {
		entries, err = efMultiShardGGUFEntries(root, int(*count))
		if err != nil {
			return nil, wrapModelManifestErr(err)
		}
	} else {
		entries = []map[string]any{entry}
	}
	return map[string]any{"kind": "gguf", "path": root, "files": entries}, nil
}

// EngineFitRuntimeManifest recomputes the frozen model manifest matching plan["definition"],
// matching platforms/model_asset_manifest.py:runtime_manifest.
func EngineFitRuntimeManifest(plan map[string]any) (map[string]any, error) {
	model := asMap(plan["model"])
	modelPath := asString(model["path"])
	if asString(plan["definition"]) != "engine_fit_plan.v1" {
		defVal, hasDef := model["definition"]
		defStr, _ := defVal.(string)
		return EngineFitModelAssetManifest(modelPath, defStr, hasDef)
	}
	return EngineFitModelManifest(modelPath, "")
}

func efSingleGGUFEntry(
	target string,
	expectedCount *int64,
	expectedIndex *int64,
) (string, map[string]any, *int64, *int64, error) {
	resolved, err := evidence.ResolvePathStrict(target)
	if err != nil {
		return "", nil, nil, nil, err
	}
	st, err := engineFitPathStamp(resolved, false)
	if err != nil {
		return "", nil, nil, nil, err
	}
	if !st.IsReg || strings.ToLower(efPathSuffix(filepath.Base(resolved))) != ".gguf" {
		return "", nil, nil, nil, preflightErr("engine_fit_single_gguf_required")
	}
	meta, err := config.ReadGGUFMetadata(resolved, "split.count", "split.no")
	if err != nil {
		return "", nil, nil, nil, err
	}
	count, badCount := efOptStrictInt(meta["split.count"])
	index, badIndex := efOptStrictInt(meta["split.no"])
	if badCount || badIndex ||
		(expectedCount != nil && count != nil && *count != *expectedCount) ||
		(expectedCount != nil && index != nil && expectedIndex != nil && *index != *expectedIndex) {
		return "", nil, nil, nil, preflightErr("engine_fit_split_gguf_unsupported")
	}
	after, err := engineFitPathStamp(resolved, false)
	if err != nil || after != st {
		return "", nil, nil, nil, preflightErr("engine_fit_model_changed_during_stat")
	}
	name := filepath.Base(resolved)
	if expectedCount != nil {
		name = filepath.Base(target)
	}
	entry := map[string]any{"path": name, "size": st.Size, "mtime_ns": st.MtimeNS}
	return resolved, entry, count, index, nil
}

func efMultiShardGGUFEntries(root string, total int) ([]map[string]any, error) {
	prefix, idx, parsedTotal, ok := ParseGGUFShardFilename(filepath.Base(root))
	if !ok || idx != 1 || parsedTotal != total {
		return nil, preflightErr("engine_fit_split_gguf_incomplete")
	}
	parent := filepath.Dir(root)
	expCount := int64(total)
	entries := make([]map[string]any, 0, total)
	for shardNo := 1; shardNo <= total; shardNo++ {
		shardPath := evidence.JoinRaw(parent, fmt.Sprintf("%s-%05d-of-%05d.gguf", prefix, shardNo, total))
		if _, err := os.Lstat(shardPath); err != nil {
			return nil, preflightErr("engine_fit_split_gguf_incomplete")
		}
		expIdx := int64(shardNo - 1)
		_, entry, _, _, err := efSingleGGUFEntry(shardPath, &expCount, &expIdx)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
