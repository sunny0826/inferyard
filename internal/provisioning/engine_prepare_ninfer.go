package provisioning

import (
	"archive/tar"
	"archive/zip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

func isSharedLibFilename(name string) bool {
	return strings.HasPrefix(name, "lib") && (strings.HasSuffix(name, ".so") || strings.Contains(name, ".so."))
}

type runtimeLibEntry struct {
	archivePath, archiveKind, memberName, basename, symlinkTarget string
	size                                                          int64
	isSymlink                                                     bool
}
type runtimeLibSig struct {
	size      int64
	link      string
	isSymlink bool
}

func scanRuntimeSharedLibs(archivePaths []string) ([]runtimeLibEntry, error) {
	var planned []runtimeLibEntry
	seen := map[string]runtimeLibSig{}
	record := func(item runtimeLibEntry) error {
		sig := runtimeLibSig{size: item.size}
		if item.isSymlink {
			sig = runtimeLibSig{size: -1, link: item.symlinkTarget, isSymlink: true}
		}
		if prev, ok := seen[item.basename]; ok && prev != sig {
			return NewPrepError("runtime_library_collision", 2, nil)
		}
		seen[item.basename] = sig
		planned = append(planned, item)
		return nil
	}
	for _, archivePath := range archivePaths {
		lower, before := strings.ToLower(filepath.Base(archivePath)), len(planned)
		var err error
		switch {
		case strings.HasSuffix(lower, ".whl") || strings.HasSuffix(lower, ".zip"):
			err = scanZipRuntimeLibs(archivePath, record)
		case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
			err = scanTarRuntimeLibs(archivePath, record)
		default:
			err = NewPrepError("engine_unpack_failed", 2, nil)
		}
		if err != nil {
			return nil, err
		}
		if len(planned) == before {
			return nil, NewPrepError("runtime_asset_mismatch", 2, nil)
		}
	}
	return planned, nil
}

func scanZipRuntimeLibs(archivePath string, record func(runtimeLibEntry) error) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return NewPrepError("engine_unpack_failed", 2, nil)
	}
	defer zr.Close()
	entries, err := ZipEntries(&zr.Reader)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if base := path.Base(name); isSharedLibFilename(base) {
			if err := record(runtimeLibEntry{
				archivePath: archivePath, archiveKind: "zip", memberName: name,
				basename: base, size: int64(entries[name].UncompressedSize64),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func scanTarRuntimeLibs(archivePath string, record func(runtimeLibEntry) error) error {
	f, gz, tr, err := openTarGz(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close(); _ = f.Close() }()
	symlinks := map[string]string{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return NewPrepError("engine_unpack_failed", 2, nil)
		}
		isDir := hdr.Typeflag == tar.TypeDir
		safeName, skip, err := normalizeTarName(hdr.Name, isDir)
		if err != nil {
			return err
		}
		if skip || isDir {
			continue
		}
		base := path.Base(safeName)
		if hdr.Typeflag == tar.TypeSymlink {
			if err := validateTarLink(safeName, hdr.Linkname); err != nil {
				return err
			}
			symlinks[safeName] = hdr.Linkname
			if isSharedLibFilename(base) && !strings.Contains(hdr.Linkname, "/") {
				if err := record(runtimeLibEntry{
					archivePath: archivePath, archiveKind: "tar_gz", memberName: safeName,
					basename: base, symlinkTarget: path.Base(hdr.Linkname), isSymlink: true,
				}); err != nil {
					return err
				}
			}
		} else if (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA) && isSharedLibFilename(base) {
			if err := record(runtimeLibEntry{
				archivePath: archivePath, archiveKind: "tar_gz", memberName: safeName,
				basename: base, size: hdr.Size,
			}); err != nil {
				return err
			}
		}
	}
	return resolveVirtualSymlinks(symlinks)
}

func installRuntimeSharedLibs(planned []runtimeLibEntry, out *outputDir, engineRel string) ([]string, error) {
	if len(planned) == 0 {
		return nil, nil
	}
	parent := path.Dir(engineRel)
	relFor := func(name string) string {
		if parent == "." || parent == "" {
			return name
		}
		return parent + "/" + name
	}
	written, byArchive, order := map[string]bool{}, map[string][]runtimeLibEntry{}, []string(nil)
	for _, item := range planned {
		if _, exists := byArchive[item.archivePath]; !exists {
			order = append(order, item.archivePath)
		}
		byArchive[item.archivePath] = append(byArchive[item.archivePath], item)
	}
	installOne := func(item runtimeLibEntry, openFn func() (io.ReadCloser, error)) error {
		if written[item.basename] {
			return nil
		}
		relTarget := relFor(item.basename)
		dest := filepath.Join(out.path, filepath.FromSlash(relTarget))
		if _, err := os.Lstat(dest); err == nil {
			return NewPrepError("runtime_library_collision", 2, nil)
		}
		if item.isSymlink {
			if err := os.Symlink(item.symlinkTarget, dest); err != nil {
				return err
			}
		} else {
			rc, err := openFn()
			if err != nil {
				return NewPrepError("engine_unpack_failed", 2, nil)
			}
			_, wErr := out.writeStream(relTarget, rc)
			_ = rc.Close()
			if wErr != nil {
				return wErr
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(dest, 0o755); err != nil {
					return err
				}
			}
		}
		written[item.basename] = true
		return nil
	}
	for _, archivePath := range order {
		if err := extractRuntimeLibArchive(archivePath, byArchive[archivePath], installOne); err != nil {
			return nil, err
		}
	}
	if err := out.verifyIdentity(); err != nil {
		return nil, err
	}
	rootResolved, err := evidence.ResolvePathStrict(out.path)
	if err != nil {
		return nil, NewPrepError("unsafe_archive_entry", 2, nil)
	}
	sorted := make([]string, 0, len(written))
	for name := range written {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	for _, name := range sorted {
		cand := filepath.Join(out.path, filepath.FromSlash(relFor(name)))
		if info, err := os.Lstat(cand); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if resolved, rErr := evidence.ResolvePath(cand); rErr != nil || !isRelativeTo(resolved, rootResolved) {
				return nil, NewPrepError("unsafe_archive_entry", 2, nil)
			}
		}
	}
	return sorted, nil
}

func extractRuntimeLibArchive(
	archivePath string, entries []runtimeLibEntry,
	installOne func(runtimeLibEntry, func() (io.ReadCloser, error)) error,
) error {
	if entries[0].archiveKind == "zip" {
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return NewPrepError("engine_unpack_failed", 2, nil)
		}
		defer zr.Close()
		byName := make(map[string]*zip.File, len(zr.File))
		for _, f := range zr.File {
			byName[f.Name] = f
		}
		for _, item := range entries {
			zf := byName[item.memberName]
			if err := installOne(item, func() (io.ReadCloser, error) {
				if zf == nil {
					return nil, errors.New("missing zip member")
				}
				return zf.Open()
			}); err != nil {
				return err
			}
		}
		return nil
	}
	wanted := make(map[string]runtimeLibEntry, len(entries))
	for _, item := range entries {
		wanted[item.memberName] = item
	}
	f, gz, tr, err := openTarGz(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close(); _ = f.Close() }()
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return NewPrepError("engine_unpack_failed", 2, nil)
		}
		if safeName, skip, nErr := normalizeTarName(hdr.Name, hdr.Typeflag == tar.TypeDir); nErr == nil && !skip {
			if item, ok := wanted[safeName]; ok {
				if err := installOne(item, func() (io.ReadCloser, error) { return io.NopCloser(tr), nil }); err != nil {
					return err
				}
			}
		}
	}
}

func remapStagedPath(raw, stagedRoot, finalOut string) string {
	if isRelativeTo(raw, stagedRoot) {
		if rel, err := filepath.Rel(stagedRoot, raw); err == nil {
			if rel == "." {
				return finalOut
			}
			return filepath.Join(finalOut, rel)
		}
	}
	return raw
}

func copyNInferRuntimeLib(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
	if err != nil {
		return err
	}
	_, cErr := io.CopyBuffer(out, in, make([]byte, archiveCopyBuf))
	if sErr := out.Sync(); cErr == nil {
		cErr = sErr
	}
	if clErr := out.Close(); cErr == nil {
		cErr = clErr
	}
	return cErr
}

// finalizeNInferBundle copies bundled runtime/cuda shared libraries alongside the NInfer binary
// and writes installation.json (family: "ninfer") with paths remapped to finalOut.
func finalizeNInferBundle(out *outputDir, stagedEngine, finalOut string) error {
	cudaDirs := []string{filepath.Join(out.path, "runtime", "cuda")}
	if entries, err := os.ReadDir(out.path); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			child := filepath.Join(out.path, ent.Name())
			if isRegularDir(child) {
				cudaDirs = append(cudaDirs, filepath.Join(child, "runtime", "cuda"))
			}
		}
	}
	engineDir := filepath.Dir(stagedEngine)
	for _, cudaDir := range cudaDirs {
		if !isRegularDir(cudaDir) {
			continue
		}
		libs, err := os.ReadDir(cudaDir)
		if err != nil {
			continue
		}
		sort.Slice(libs, func(i, j int) bool { return libs[i].Name() < libs[j].Name() })
		for _, ent := range libs {
			low := strings.ToLower(ent.Name())
			if !strings.HasSuffix(low, ".dll") && !strings.Contains(low, ".so") {
				continue
			}
			src := filepath.Join(cudaDir, ent.Name())
			info, lErr := os.Lstat(src)
			if lErr != nil || isLinkedInfo(info) || !info.Mode().IsRegular() {
				continue
			}
			dst := filepath.Join(engineDir, ent.Name())
			if _, sErr := os.Stat(dst); sErr == nil {
				continue
			}
			if err := copyNInferRuntimeLib(src, dst, info.Mode()); err != nil {
				return err
			}
		}
	}

	resolvedCWD, err := evidence.ResolvePathStrict(engineDir)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"schema_version":    int64(evidence.SchemaVersion),
		"definition":        "local-engine-installation.v1",
		"family":            "ninfer",
		"executable":        filepath.Clean(stagedEngine),
		"working_directory": resolvedCWD,
		"runtime_roots":     []any{resolvedCWD},
		"environment":       map[string]any{},
	}
	installation, err := config.ValidateInstallationDeclaration(payload)
	if err != nil {
		return err
	}
	if finalOut != "" {
		stagedRoot, err := evidence.ResolvePathStrict(out.path)
		if err != nil {
			return err
		}
		if exe, ok := installation["executable"].(string); ok {
			installation["executable"] = remapStagedPath(exe, stagedRoot, finalOut)
		}
		if wd, ok := installation["working_directory"].(string); ok {
			installation["working_directory"] = remapStagedPath(wd, stagedRoot, finalOut)
		}
		if rawRoots, ok := installation["runtime_roots"].([]any); ok {
			remapped := make([]any, len(rawRoots))
			for i, item := range rawRoots {
				if s, ok := item.(string); ok {
					remapped[i] = remapStagedPath(s, stagedRoot, finalOut)
				} else {
					remapped[i] = item
				}
			}
			installation["runtime_roots"] = remapped
		}
	}
	_, err = out.writeJSON("installation.json", installation)
	return err
}
