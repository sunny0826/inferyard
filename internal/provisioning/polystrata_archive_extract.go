package provisioning

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"inferyard/internal/evidence"
)

func psStripSingleRoot(names []string, requireAny ...string) string {
	if len(names) == 0 {
		return ""
	}
	root, set := "", make(map[string]bool, len(names))
	for _, n := range names {
		i := strings.IndexByte(n, '/')
		if i <= 0 || (root != "" && root != n[:i]) {
			return ""
		}
		root, set[n] = n[:i], true
	}
	if len(requireAny) == 0 {
		return root + "/"
	}
	for _, m := range requireAny {
		if set[root+"/"+m] {
			return root + "/"
		}
	}
	return ""
}

func psStripPrefix(name, prefix string) (string, bool) {
	if name == "" || (prefix != "" && name == strings.TrimSuffix(prefix, "/")) {
		return "", false
	}
	return strings.TrimPrefix(name, prefix), true
}

func psWalkTar(archivePath string, fn func(*tar.Header, io.Reader) error) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	for tr := tar.NewReader(gz); ; {
		h, rErr := tr.Next()
		if errors.Is(rErr, io.EOF) {
			return nil
		}
		if rErr != nil {
			return rErr
		}
		if isTarMetaHeader(h.Typeflag) {
			continue
		}
		if err := fn(h, tr); err != nil {
			return err
		}
	}
}

func psExtractSafeTar(archivePath, outDir string, stripFn func([]string) string, isReserved func(string) bool, validate func(map[string]bool) error, forceExec map[string]bool) error {
	unpackErr, unsafeErr := NewPrepError("engine_unpack_failed", 2, nil), NewPrepError("unsafe_archive_entry", 2, nil)
	var headers []*tar.Header
	if err := psWalkTar(archivePath, func(h *tar.Header, _ io.Reader) error {
		cp := *h
		headers = append(headers, &cp)
		return nil
	}); err != nil {
		return unpackErr
	}
	prefix := ""
	if stripFn != nil {
		var nonDirs []string
		roots := map[string]bool{}
		for _, h := range headers {
			n, skip, err := normalizeTarName(h.Name, h.Typeflag == tar.TypeDir)
			if err != nil {
				return err
			}
			if !skip {
				roots[strings.SplitN(n, "/", 2)[0]] = true
				if h.Typeflag != tar.TypeDir {
					nonDirs = append(nonDirs, n)
				}
			}
		}
		if len(roots) == 1 {
			prefix = stripFn(nonDirs)
		}
	}
	dirs, nonDirs, files, symlinks := map[string]string{}, map[string]string{}, map[string]bool{}, map[string]string{}
	for _, h := range headers {
		n, skip, err := normalizeTarName(h.Name, h.Typeflag == tar.TypeDir)
		if err != nil {
			return err
		}
		safe, keep := psStripPrefix(n, prefix)
		if skip || !keep {
			continue
		}
		if isReserved != nil && isReserved(safe) {
			return unsafeErr
		}
		folded := foldCase(safe)
		if h.Typeflag == tar.TypeDir {
			if nonDirs[folded] != "" || (dirs[folded] != "" && dirs[folded] != safe) {
				return unsafeErr
			}
			dirs[folded] = safe
			continue
		}
		if dirs[folded] != "" || nonDirs[folded] != "" {
			return unsafeErr
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			nonDirs[folded], files[safe] = safe, true
		case tar.TypeSymlink:
			if err := validateTarLink(safe, h.Linkname); err != nil {
				return err
			}
			nonDirs[folded], symlinks[safe] = safe, h.Linkname
		case tar.TypeLink:
			ln, skip2, lErr := normalizeTarName(h.Linkname, false)
			tgt, keep2 := psStripPrefix(ln, prefix)
			if lErr != nil || skip2 || !keep2 || !files[tgt] {
				return unsafeErr
			}
			nonDirs[folded], files[safe] = safe, true
		default:
			return unsafeErr
		}
	}
	allNames, blocked := make([]string, 0, len(dirs)+len(nonDirs)), make(map[string]bool, len(nonDirs))
	for _, v := range dirs {
		allNames = append(allNames, v)
	}
	for k, v := range nonDirs {
		allNames, blocked[k] = append(allNames, v), true
	}
	if err := checkParentCollisions(allNames, blocked); err != nil {
		return err
	}
	if err := resolveVirtualSymlinks(symlinks); err != nil {
		return err
	}
	if validate != nil {
		if err := validate(files); err != nil {
			return err
		}
	}
	return withStagedOutput(outDir, func(out *outputDir) error {
		if err := psWalkTar(archivePath, func(h *tar.Header, r io.Reader) error {
			n, skip, _ := normalizeTarName(h.Name, h.Typeflag == tar.TypeDir)
			safe, keep := psStripPrefix(n, prefix)
			if skip || !keep {
				return nil
			}
			switch h.Typeflag {
			case tar.TypeDir:
				_, err := out.mkdir(safe)
				return err
			case tar.TypeReg, tar.TypeRegA:
				dst, err := out.writeStream(safe, r)
				if err == nil && !psIsWindowsRuntime() && ((h.Mode&0o111) != 0 || forceExec[strings.ToLower(path.Base(safe))]) {
					_ = os.Chmod(dst, 0o755)
				}
				return err
			case tar.TypeLink:
				ln, _, _ := normalizeTarName(h.Linkname, false)
				tgt, _ := psStripPrefix(ln, prefix)
				src := filepath.Join(out.path, filepath.FromSlash(tgt))
				sf, err := os.Open(src)
				if err != nil {
					return err
				}
				si, _ := sf.Stat()
				dst, wErr := out.writeStream(safe, sf)
				_ = sf.Close()
				if wErr == nil && !psIsWindowsRuntime() && si != nil && si.Mode().Perm()&0o111 != 0 {
					_ = os.Chmod(dst, 0o755)
				}
				return wErr
			case tar.TypeSymlink:
				if parent := path.Dir(safe); parent != "." && parent != "" {
					if _, err := out.mkdir(parent); err != nil {
						return err
					}
				}
				return os.Symlink(h.Linkname, filepath.Join(out.path, filepath.FromSlash(safe)))
			}
			return nil
		}); err != nil {
			var pe *PreparationError
			if errors.As(err, &pe) {
				return err
			}
			return unpackErr
		}
		rootRes, err := evidence.ResolvePathStrict(out.path)
		if err != nil {
			return unsafeErr
		}
		for rel := range symlinks {
			if res, rErr := evidence.ResolvePath(filepath.Join(out.path, filepath.FromSlash(rel))); rErr != nil || !psIsWithinRoot(res, rootRes) {
				return unsafeErr
			}
		}
		return out.verifyIdentity()
	})
}

func psExtractSafeZip(archivePath, outDir string, stripFn func([]string) string, isReserved func(string) bool, validate func(map[string]bool) error, forceExec map[string]bool) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return NewPrepError("engine_unpack_failed", 2, nil)
	}
	defer zr.Close()
	entries, err := ZipEntries(&zr.Reader)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	prefix := ""
	if stripFn != nil {
		prefix = stripFn(keys)
	}
	mapped, fileSet := make(map[string]*zip.File, len(entries)), make(map[string]bool, len(entries))
	for name, zf := range entries {
		rel := strings.TrimPrefix(name, prefix)
		if isReserved != nil && isReserved(rel) {
			return NewPrepError("unsafe_archive_entry", 2, nil)
		}
		mapped[rel], fileSet[rel] = zf, true
	}
	if validate != nil {
		if err := validate(fileSet); err != nil {
			return err
		}
	}
	return withStagedOutput(outDir, func(out *outputDir) error {
		rels := make([]string, 0, len(mapped))
		for rel := range mapped {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		for _, rel := range rels {
			zf := mapped[rel]
			rc, oErr := zf.Open()
			if oErr != nil {
				return NewPrepError("engine_unpack_failed", 2, nil)
			}
			dst, wErr := out.writeStream(rel, rc)
			_ = rc.Close()
			if wErr != nil {
				return wErr
			}
			if !psIsWindowsRuntime() && (((zf.ExternalAttrs>>16)&0o111) != 0 || forceExec[strings.ToLower(path.Base(rel))]) {
				_ = os.Chmod(dst, 0o755)
			}
		}
		return out.verifyIdentity()
	})
}
