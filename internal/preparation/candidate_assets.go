package preparation

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/provisioning"
)

func candReadGGUFTemplate(modelPath string) (map[string]any, []byte, error) {
	md, err := config.ReadGGUFMetadata(modelPath)
	if err != nil {
		var pe *os.PathError
		var se *os.SyscallError
		if errors.As(err, &pe) || errors.As(err, &se) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return nil, nil, err
		}
		return nil, nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	rawTpl := md["tokenizer.chat_template"]
	if rawTpl == nil || rawTpl == "" || rawTpl == false || rawTpl == int64(0) || rawTpl == uint64(0) || rawTpl == float64(0) {
		rawTpl = md["tokenizer.chat_template.default"]
	}
	tpl, ok := rawTpl.(string)
	if !ok || strings.TrimSpace(tpl) == "" || !utf8.ValidString(tpl) {
		return nil, nil, provisioning.NewPrepError("model_chat_template_required", 2, nil)
	}
	return md, []byte(tpl), nil
}

func candVerifyReceipt(receiptPath, expectedMode string) (*validatedReceiptProfile, string, string, error) {
	profile, root, err := validateReceiptDocument(receiptPath)
	if err != nil {
		return nil, "", "", err
	}
	if expectedMode != "" && profile.mode != expectedMode {
		return nil, "", "", provisioning.NewPrepError("runtime_profile_mismatch", 2, nil)
	}
	_, manifestRel, _, expected, err := computeOutputFiles(profile.members)
	if err != nil {
		return nil, "", "", err
	}
	actual := map[string]bool{}
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if p == root {
			return nil
		}
		if isSymlinkPath(p) {
			return provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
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
		return nil, "", "", walkErr
	}
	if !actual[manifestRel] {
		return nil, "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	for rel, member := range expected {
		if !actual[rel] {
			return nil, "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
		}
		fp, err := insideReceiptFile(root, rel)
		if err != nil {
			return nil, "", "", err
		}
		info, err := os.Stat(fp)
		if err != nil || info.Size() != member.bytes {
			return nil, "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
		}
	}
	manifestPath, err := insideReceiptFile(root, manifestRel)
	if err != nil {
		return nil, "", "", err
	}
	manifestDoc, err := readStrictJSON(manifestPath, "runtime_receipt_invalid")
	if err != nil {
		return nil, "", "", err
	}
	if !exactJSONValue(manifestDoc, profile.librariesAny) {
		return nil, "", "", provisioning.NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	enginePath, err := insideReceiptFile(root, profile.engineBinary)
	if err != nil {
		return nil, "", "", err
	}
	return profile, enginePath, manifestPath, nil
}

func candResolveRegisteredBundle(spec string) (string, []byte, map[string]any, error) {
	if strings.TrimSpace(spec) == "" {
		return "", nil, nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	known, err := bundles.BundleNames()
	if err != nil {
		return "", nil, nil, provisioning.NewPrepError("package_resource_invalid", 4, nil)
	}
	isRegistered := false
	for _, name := range known {
		if name == spec {
			isRegistered = true
			break
		}
	}
	if !isRegistered {
		return "", nil, nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	raw, err := bundles.BundleBytes(spec)
	if err != nil {
		return "", nil, nil, provisioning.NewPrepError("package_resource_invalid", 4, nil)
	}
	doc, err := bundles.ValidateBundleBytes(raw)
	if err != nil {
		return "", nil, nil, provisioning.NewPrepError("package_resource_invalid", 4, nil)
	}
	return spec, raw, doc, nil
}

func candLoadLocalBundle(bundlePath string) (map[string]any, error) {
	raw, err := config.ReadDocument(bundlePath)
	if err != nil {
		return nil, err
	}
	return bundles.ValidateBundleBytes(raw)
}
