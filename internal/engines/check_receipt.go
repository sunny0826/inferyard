package engines

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var (
	receiptRequiredKeys = []string{
		"kind", "schema_version", "profile", "profile_sha256", "platform", "architecture",
		"mode", "engine_release", "archives", "engine_binary", "runtime_library_manifest",
		"engine_sha256", "libraries", "version", "model_requests_sent", "ready_to_run",
	}
	profileCopyKeys = []string{
		"profile", "platform", "architecture", "mode", "engine_release", "archives",
		"engine_binary", "runtime_library_manifest", "libraries",
	}
)

func readJSONWithLimit(filePath string, limit int64, reason string) (any, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit || !utf8.Valid(raw) {
		return nil, &preparationError{reason: reason, code: 2}
	}
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, &preparationError{reason: reason, code: 2}
	}
	return val, nil
}

func verifyReceipt(receiptPath string, env legacyEnv) (*validatedProfile, string, error) {
	profile, root, err := validateReceiptDocument(receiptPath, env)
	if err != nil {
		return nil, "", err
	}
	if err := verifyFiles(root, profile, true); err != nil {
		return nil, "", err
	}
	manifestPath, err := insideFile(root, profile.runtimeLibraryManifest)
	if err != nil {
		return nil, "", err
	}
	manifestDoc, err := readJSONWithLimit(manifestPath, maxReceiptJSONBytes, "runtime_receipt_invalid")
	if err != nil {
		return nil, "", err
	}
	if !exactValue(manifestDoc, profile.librariesAny) {
		return nil, "", &preparationError{reason: "runtime_asset_mismatch", code: 2}
	}
	return profile, filepath.Join(root, filepath.FromSlash(profile.engineBinary)), nil
}

func validateReceiptDocument(rawPath string, env legacyEnv) (*validatedProfile, string, error) {
	absPath, err := evidence.AbsolutePreserveLinks(rawPath)
	if err != nil {
		return nil, "", err
	}
	linked, err := isLinked(absPath)
	if err != nil {
		return nil, "", err
	}
	if linked || !isRegularFile(absPath) {
		return nil, "", &preparationError{reason: "runtime_receipt_invalid", code: 2}
	}
	parsed, err := readJSONWithLimit(absPath, maxReceiptJSONBytes, "runtime_receipt_invalid")
	if err != nil {
		return nil, "", err
	}
	receipt, ok := parsed.(map[string]any)
	if !ok || !hasExactKeySet(receipt, receiptRequiredKeys) {
		return nil, "", &preparationError{reason: "runtime_receipt_invalid", code: 2}
	}
	profileName, ok := receipt["profile"].(string)
	if !ok {
		return nil, "", &preparationError{reason: "runtime_receipt_invalid", code: 2}
	}
	profile, digest, err := loadProfile(profileName, env)
	if err != nil {
		return nil, "", err
	}
	expected := map[string]any{
		"kind":                "community_runtime_receipt.v1",
		"schema_version":      int64(evidence.SchemaVersion),
		"profile_sha256":      digest,
		"model_requests_sent": int64(0),
		"ready_to_run":        false,
		"engine_sha256":       profile.libraries["llama-server.exe"],
	}
	for _, k := range profileCopyKeys {
		expected[k] = profile.raw[k]
	}
	for k, want := range expected {
		if !exactValue(receipt[k], want) {
			return nil, "", &preparationError{reason: "runtime_profile_mismatch", code: 2}
		}
	}
	verMap, ok := receipt["version"].(map[string]any)
	if !ok || !hasExactKeySet(verMap, []string{"argv", "returncode", "stdout", "stderr"}) {
		return nil, "", &preparationError{reason: "runtime_receipt_invalid", code: 2}
	}
	rc, okRC := exactInt(verMap["returncode"])
	_, okOut := verMap["stdout"].(string)
	_, okErr := verMap["stderr"].(string)
	if !exactValue(verMap["argv"], []any{"--version"}) || !okRC || rc != 0 || !okOut || !okErr {
		return nil, "", &preparationError{reason: "runtime_receipt_invalid", code: 2}
	}
	parentRaw, _ := splitParentBaseRaw(absPath)
	if linkedParent, lErr := isLinked(parentRaw); lErr == nil && linkedParent {
		return profile, parentRaw, nil
	}
	rootDir, err := evidence.ResolvePathStrict(parentRaw)
	if err != nil {
		rootDir = parentRaw
	}
	return profile, rootDir, nil
}

func insideFile(root, relative string) (string, error) {
	if _, err := safeMember(relative, false); err != nil {
		return "", err
	}
	absRoot, err := evidence.AbsolutePreserveLinks(root)
	if err != nil {
		return "", err
	}
	rootLinked, err := isLinked(absRoot)
	if err != nil || rootLinked || !isDir(absRoot) {
		return "", &preparationError{reason: "runtime_asset_mismatch", code: 2}
	}
	current := absRoot
	for _, part := range strings.Split(relative, "/") {
		current = filepath.Join(current, part)
		partLinked, err := isLinked(current)
		if err != nil || partLinked {
			return "", &preparationError{reason: "runtime_asset_mismatch", code: 2}
		}
	}
	info, err := os.Stat(current)
	if err != nil || !info.Mode().IsRegular() {
		return "", &preparationError{reason: "runtime_asset_mismatch", code: 2}
	}
	resCur, err1 := evidence.ResolvePathStrict(current)
	resRoot, err2 := evidence.ResolvePathStrict(absRoot)
	if err1 != nil || err2 != nil || !isWithinDir(resCur, resRoot) {
		return "", &preparationError{reason: "runtime_asset_mismatch", code: 2}
	}
	return current, nil
}

func verifyFiles(root string, profile *validatedProfile, metadata bool) error {
	_, manifest, _, expected, err := outputFiles(profile.members)
	if err != nil {
		return err
	}
	actual := map[string]bool{}
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		linked, lErr := isLinked(p)
		if lErr != nil || linked {
			return &preparationError{reason: "runtime_asset_mismatch", code: 2}
		}
		if !d.IsDir() {
			rel, rErr := filepath.Rel(root, p)
			if rErr != nil {
				return rErr
			}
			actual[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	if walkErr != nil {
		return walkErr
	}
	if metadata && !actual[manifest] {
		return &preparationError{reason: "runtime_asset_mismatch", code: 2}
	}
	for rel, member := range expected {
		if !actual[rel] {
			return &preparationError{reason: "runtime_asset_mismatch", code: 2}
		}
		filePath, err := insideFile(root, rel)
		if err != nil {
			return err
		}
		info, err := os.Stat(filePath)
		if err != nil || info.Size() != member.bytes {
			return &preparationError{reason: "runtime_asset_mismatch", code: 2}
		}
	}
	return nil
}
