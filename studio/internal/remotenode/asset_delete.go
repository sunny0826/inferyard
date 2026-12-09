package remotenode

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"inferyard/studio/internal/remote"
)

type allowedRootPair struct {
	rawRoot      string
	resolvedRoot string
}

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
	if isLinkOrReparse(info) {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
	}
	resolvedTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_not_found"}
	}
	matchingRoots := findMatchingAllowedRoots(resolvedTarget, allowedRoots)
	if len(matchingRoots) == 0 {
		return "", 0, &remote.RPCError{Code: "invalid_params", Message: "asset_delete_outside_allowed_roots"}
	}
	if rpcErr := checkNoLinkAncestors(targetPath, matchingRoots); rpcErr != nil {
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

func findMatchingAllowedRoots(resolvedTarget string, allowedRoots []string) []allowedRootPair {
	seen := make(map[string]struct{}, len(allowedRoots))
	out := make([]allowedRootPair, 0, len(allowedRoots))
	for _, root := range allowedRoots {
		if !isRawAbsolutePath(root) {
			continue
		}
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil || !isExistingDir(resolvedRoot) {
			continue
		}
		if _, dup := seen[resolvedRoot]; dup {
			continue
		}
		seen[resolvedRoot] = struct{}{}
		if isPathStrictlyWithin(resolvedTarget, resolvedRoot) {
			out = append(out, allowedRootPair{
				rawRoot:      filepath.Clean(root),
				resolvedRoot: resolvedRoot,
			})
		}
	}
	return out
}

func checkNoLinkAncestors(targetPath string, matchingRoots []allowedRootPair) *remote.RPCError {
	normTarget := filepath.Clean(targetPath)
	for _, pair := range matchingRoots {
		base := ""
		if isPathStrictlyWithin(normTarget, pair.resolvedRoot) {
			base = pair.resolvedRoot
		} else if isPathStrictlyWithin(normTarget, pair.rawRoot) {
			base = pair.rawRoot
		}
		if base == "" {
			continue
		}
		return checkAncestorSegments(base, normTarget)
	}
	return &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
}

func checkAncestorSegments(base, normTarget string) *remote.RPCError {
	rel, err := filepath.Rel(base, normTarget)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
	}
	cur := base
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, lstatErr := os.Lstat(cur)
		if lstatErr != nil {
			return &remote.RPCError{Code: "invalid_params", Message: "asset_delete_not_found"}
		}
		if isLinkOrReparse(info) {
			return &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
		}
	}
	return nil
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
		info, infoErr := os.Lstat(p)
		if infoErr != nil {
			return infoErr
		}
		if isLinkOrReparse(info) {
			guardErr = &remote.RPCError{Code: "invalid_params", Message: "asset_delete_symlink_refused"}
			return fs.SkipAll
		}
		if !info.IsDir() {
			if _, marker := sealedEvidenceMarkers[d.Name()]; marker {
				guardErr = &remote.RPCError{Code: "invalid_params", Message: "asset_delete_protected_evidence"}
				return fs.SkipAll
			}
			if info.Mode().IsRegular() {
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
