package analysis

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var lineageArtifactKeys = []string{
	"tokenizer", "conversion_tool", "conversion_recipe",
	"quantization_tool", "quantization_recipe", "output",
}

func isWithinResolvedRoot(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func sameFileFingerprint(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().UnixNano() == b.ModTime().UnixNano()
}

func verifyLineageFile(root string, reference any, expected string) (map[string]any, error) {
	result := map[string]any{
		"expected_sha256": expected, "sha256": nil, "bytes": nil, "status": "unknown",
	}
	if reference == nil {
		result["reason"] = "file_binding_missing"
		return result, nil
	}
	refStr, ok := reference.(string)
	if !ok || refStr == "" {
		return nil, &ContractError{Field: "lineage.files", Reason: "requires nonempty relative file paths"}
	}
	if filepath.IsAbs(refStr) || strings.HasPrefix(refStr, "/") ||
		slices.Contains(strings.Split(filepath.ToSlash(refStr), "/"), "..") {
		return nil, &ContractError{Field: "lineage.files", Reason: "file path escapes root"}
	}
	resolvedRoot, err := evidence.ResolvePath(root)
	if err != nil {
		result["reason"] = "file_unreadable"
		return result, nil
	}
	resolvedPath, err := evidence.ResolvePath(evidence.JoinRaw(resolvedRoot, refStr))
	if err != nil {
		result["reason"] = "file_unreadable"
		return result, nil
	}
	if !isWithinResolvedRoot(resolvedPath, resolvedRoot) {
		return nil, &ContractError{Field: "lineage.files", Reason: "file path escapes root"}
	}
	linfo, err := os.Lstat(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			result["reason"] = "file_missing_or_removed"
		} else {
			result["reason"] = "file_unreadable"
		}
		return result, nil
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		result["reason"] = "file_unreadable"
		return result, nil
	}
	if !linfo.Mode().IsRegular() {
		result["reason"] = "not_regular_file"
		return result, nil
	}
	f, err := os.Open(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			result["reason"] = "file_missing_or_removed"
		} else {
			result["reason"] = "file_unreadable"
		}
		return result, nil
	}
	before, bErr := f.Stat()
	if bErr != nil || !before.Mode().IsRegular() {
		_ = f.Close()
		if bErr == nil {
			result["reason"] = "not_regular_file"
		} else {
			result["reason"] = "file_unreadable"
		}
		return result, nil
	}
	h := sha256.New()
	if _, cErr := io.Copy(h, f); cErr != nil {
		_ = f.Close()
		result["reason"] = "file_unreadable"
		return result, nil
	}
	after, aErr := f.Stat()
	_ = f.Close()
	linked, kErr := os.Lstat(resolvedPath)
	if aErr != nil || kErr != nil {
		if os.IsNotExist(kErr) {
			result["reason"] = "file_missing_or_removed"
		} else {
			result["reason"] = "file_unreadable"
		}
		return result, nil
	}
	if !sameFileFingerprint(before, after) || !sameFileFingerprint(after, linked) {
		result["reason"] = "file_changed_during_hash"
		return result, nil
	}
	dig := hex.EncodeToString(h.Sum(nil))
	result["sha256"] = dig
	result["bytes"] = after.Size()
	if dig == expected {
		result["status"], result["reason"] = "verified", nil
	} else {
		result["status"], result["reason"] = "mismatch", "file_hash_mismatch"
	}
	return result, nil
}

func verifyLineageFiles(workload, bindings map[string]any, root string) (map[string]any, error) {
	decl := asMap(workload["model_lineage"])
	if err := validateLineageDecl(decl); err != nil {
		return nil, err
	}
	recs := asMap(workload["model_lineage_records"])
	if recs == nil || !hasExactMapKeys(recs, "conversion", "quantization") {
		return nil, &ContractError{Field: "lineage.records", Reason: "invalid lineage records"}
	}
	if _, err := validateRawRecord(recs["conversion"], "lineage.records"); err != nil {
		return nil, err
	}
	if _, err := validateRawRecord(recs["quantization"], "lineage.records"); err != nil {
		return nil, err
	}
	conv, err := validateLineageRecords(workload)
	if err != nil {
		return nil, err
	}
	expected := map[string]string{}
	for _, a := range asMapSlice(decl["base_artifacts"]) {
		expected["base:"+asString(a["name"])] = asString(a["sha256"])
	}
	for _, key := range lineageArtifactKeys {
		expected[key] = asString(decl[key+"_sha256"])
	}
	expected["intermediate"] = asString(conv["output_sha256"])
	if bindings == nil {
		return nil, &ContractError{Field: "lineage.files", Reason: "unknown file binding"}
	}
	for k := range bindings {
		if _, ok := expected[k]; !ok {
			return nil, &ContractError{Field: "lineage.files", Reason: "unknown file binding"}
		}
	}
	keys := make([]string, 0, len(expected))
	for k := range expected {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]map[string]any, 0, len(keys))
	allVerified := true
	for _, k := range keys {
		row, err := verifyLineageFile(root, bindings[k], expected[k])
		if err != nil {
			return nil, err
		}
		row["artifact"] = k
		if asString(row["status"]) != "verified" {
			allVerified = false
		}
		rows = append(rows, row)
	}
	workloadSHA, err := canonicaljson.Digest(workload, true)
	if err != nil {
		return nil, err
	}
	bindingsSHA, err := canonicaljson.Digest(bindings, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"definition":            "local_lineage_file_identity.v1",
		"workload_sha256":       workloadSHA,
		"bindings_sha256":       bindingsSHA,
		"files":                 rows,
		"all_files_verified":    allVerified,
		"lineage_authenticated": false,
		"comparison_eligible":   false,
		"limitations": []string{
			"file_bytes_match_declared_hashes_only",
			"does_not_prove_execution_or_repository_revision_membership",
			"does_not_authenticate_receipt_author_or_tool_behavior",
			"no_quantization_comparison_authorization",
		},
	}, nil
}
