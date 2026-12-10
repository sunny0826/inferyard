package preparation

import (
	"os"
	"strings"

	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

var (
	receiptRequiredKeys = []string{
		"kind", "schema_version", "profile", "profile_sha256", "platform", "architecture",
		"mode", "engine_release", "archives", "engine_binary", "runtime_library_manifest",
		"engine_sha256", "libraries", "version", "model_requests_sent", "ready_to_run",
	}
	receiptCopyKeys = []string{
		"profile", "platform", "architecture", "mode", "engine_release", "archives",
		"engine_binary", "runtime_library_manifest", "libraries",
	}
)

func insideReceiptFile(root, relative string) (string, error) {
	if _, err := provisioning.SafeArchiveMember(relative, false); err != nil {
		return "", err
	}
	absRoot, err := evidence.AbsolutePreserveLinks(root)
	if err != nil || isSymlinkPath(absRoot) || !isDir(absRoot) {
		return "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	current := absRoot
	for _, part := range strings.Split(relative, "/") {
		current = evidence.JoinRaw(current, part)
		if isSymlinkPath(current) {
			return "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
		}
	}
	info, err := os.Stat(current)
	if err != nil || !info.Mode().IsRegular() {
		return "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	resCur, err1 := evidence.ResolvePathStrict(current)
	resRoot, err2 := evidence.ResolvePathStrict(absRoot)
	if err1 != nil || err2 != nil || !isRelativeTo(resCur, resRoot) {
		return "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	return current, nil
}

func validateReceiptDocument(rawPath string) (*validatedReceiptProfile, string, error) {
	absPath, err := evidence.AbsolutePreserveLinks(rawPath)
	if err != nil || isSymlinkPath(absPath) || !isRegularFile(absPath) {
		return nil, "", provisioning.NewPrepError("runtime_receipt_invalid", 2, nil)
	}
	parsed, err := readStrictJSON(absPath, "runtime_receipt_invalid")
	if err != nil {
		return nil, "", err
	}
	receipt, ok := parsed.(map[string]any)
	if !ok || !hasExactKeys(receipt, receiptRequiredKeys) {
		return nil, "", provisioning.NewPrepError("runtime_receipt_invalid", 2, nil)
	}
	profileName, ok := receipt["profile"].(string)
	if !ok {
		return nil, "", provisioning.NewPrepError("runtime_receipt_invalid", 2, nil)
	}
	profile, digest, err := loadEmbeddedReceiptProfile(profileName)
	if err != nil {
		return nil, "", err
	}
	expected := map[string]any{
		"kind": "community_runtime_receipt.v1", "schema_version": int64(SchemaVersion),
		"profile_sha256": digest, "model_requests_sent": int64(0), "ready_to_run": false,
		"engine_sha256": profile.libraries["llama-server.exe"],
	}
	for _, k := range receiptCopyKeys {
		expected[k] = profile.raw[k]
	}
	for k, want := range expected {
		if !exactJSONValue(receipt[k], want) {
			return nil, "", provisioning.NewPrepError("runtime_profile_mismatch", 2, nil)
		}
	}
	verMap, ok := receipt["version"].(map[string]any)
	if !ok || !hasExactKeys(verMap, []string{"argv", "returncode", "stdout", "stderr"}) {
		return nil, "", provisioning.NewPrepError("runtime_receipt_invalid", 2, nil)
	}
	rc, okRC := exactIntVal(verMap["returncode"])
	_, okOut := verMap["stdout"].(string)
	_, okErr := verMap["stderr"].(string)
	if !exactJSONValue(verMap["argv"], []any{"--version"}) || !okRC || rc != 0 || !okOut || !okErr {
		return nil, "", provisioning.NewPrepError("runtime_receipt_invalid", 2, nil)
	}
	parentRaw, _ := splitRawParentBase(absPath)
	if isSymlinkPath(parentRaw) {
		return profile, parentRaw, nil
	}
	rootDir, err := evidence.ResolvePathStrict(parentRaw)
	if err != nil {
		rootDir = parentRaw
	}
	return profile, rootDir, nil
}

func resolveReceiptEngine(receiptPath string) (string, string, error) {
	profile, root, err := validateReceiptDocument(receiptPath)
	if err != nil {
		return "", "", err
	}
	_, manifestRel, _, expected, err := computeOutputFiles(profile.members)
	if err != nil {
		return "", "", err
	}
	manifestPath, err := insideReceiptFile(root, manifestRel)
	if err != nil {
		return "", "", err
	}
	manifestDoc, err := readStrictJSON(manifestPath, "runtime_asset_mismatch")
	if err != nil {
		return "", "", err
	}
	if !exactJSONValue(manifestDoc, profile.librariesAny) {
		return "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	for rel, member := range expected {
		fp, err := insideReceiptFile(root, rel)
		if err != nil {
			return "", "", err
		}
		info, err := os.Stat(fp)
		if err != nil || info.Size() != member.bytes {
			return "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
		}
	}
	engPath, err := insideReceiptFile(root, profile.engineBinary)
	if err != nil {
		return "", "", err
	}
	resolvedEng, err := evidence.ResolvePathStrict(engPath)
	if err != nil {
		return "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	return resolvedEng, profile.mode, nil
}
