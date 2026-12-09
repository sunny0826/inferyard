package remotenode

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"inferyard/studio/internal/remote"
)

func deleteAssetSafely(targetPath string, allowedRoots, protectedRoots []string) (string, int64, *remote.RPCError) {
	if strings.TrimSpace(targetPath) == "" || strings.ContainsRune(targetPath, 0) {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_not_found"}
	}
	if !filepath.IsAbs(targetPath) {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_outside_allowed_roots"}
	}
	info, err := os.Lstat(targetPath)
	if err != nil {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_not_found"}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
	}
	resolvedTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_not_found"}
	}
	matchedRoot := findMatchingAllowedRoot(resolvedTarget, allowedRoots)
	if matchedRoot == "" {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_outside_allowed_roots"}
	}
	if rpcErr := checkNoSymlinkAncestors(targetPath, matchedRoot, "asset_delete_symlink_refused"); rpcErr != nil {
		return "", 0, rpcErr
	}
	if isProtectedAssetPath(resolvedTarget, protectedRoots) {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_protected_evidence"}
	}
	reclaimed, rpcErr := scanDeleteBytes(resolvedTarget, info)
	if rpcErr != nil {
		return "", 0, rpcErr
	}
	if err := os.RemoveAll(resolvedTarget); err != nil {
		return "", 0, &remote.RPCError{Code: "operation_failed", Message: err.Error()}
	}
	return resolvedTarget, reclaimed, nil
}

func findMatchingAllowedRoot(resolvedTarget string, allowedRoots []string) string {
	for _, root := range allowedRoots {
		if !isRawAbsolutePath(root) {
			continue
		}
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil || !isExistingDir(resolvedRoot) {
			continue
		}
		if isPathStrictlyWithin(resolvedTarget, resolvedRoot) {
			return resolvedRoot
		}
	}
	return ""
}

func isProtectedAssetPath(resolvedTarget string, protectedRoots []string) bool {
	for _, prot := range protectedRoots {
		if !isRawAbsolutePath(prot) {
			continue
		}
		resolvedProt := resolvePathLikePython(prot)
		if resolvedTarget == resolvedProt || isPathStrictlyWithin(resolvedTarget, resolvedProt) || isPathStrictlyWithin(resolvedProt, resolvedTarget) {
			return true
		}
	}
	return false
}

func scanDeleteBytes(resolvedTarget string, targetInfo os.FileInfo) (int64, *remote.RPCError) {
	if !targetInfo.IsDir() {
		if _, marker := sealedEvidenceMarkers[filepath.Base(resolvedTarget)]; marker {
			return 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_protected_evidence"}
		}
		if targetInfo.Mode().IsRegular() {
			return targetInfo.Size(), nil
		}
		return 0, nil
	}
	var reclaimed int64
	var guardErr *remote.RPCError
	err := filepath.WalkDir(resolvedTarget, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || p == resolvedTarget {
			return wErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			guardErr = &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
			return fs.SkipAll
		}
		if !d.IsDir() {
			if _, marker := sealedEvidenceMarkers[d.Name()]; marker {
				guardErr = &remote.RPCError{Code: "invalid_params", Message: "asset_delete_protected_evidence"}
				return fs.SkipAll
			}
			if info, infoErr := d.Info(); infoErr == nil && info.Mode().IsRegular() {
				reclaimed += info.Size()
			}
		}
		return nil
	})
	if guardErr != nil {
		return 0, guardErr
	}
	if err != nil {
		return 0, &remote.RPCError{Code: "operation_failed", Message: err.Error()}
	}
	return reclaimed, nil
}
