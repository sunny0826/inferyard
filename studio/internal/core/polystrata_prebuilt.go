package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type polystrataPrebuiltSpec struct {
	Platform string
	Backend  string
	Filename string
	URL      string
	Bytes    int64
	SHA256   string
}

var polystrataPinnedPrebuilts = map[string]polystrataPrebuiltSpec{
	"darwin/arm64": {
		Platform: "darwin/arm64",
		Backend:  "metal",
		Filename: "strata-poly-macos-arm64-f05645dc3b8f77a0.tar.gz",
		URL:      "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.5/strata-poly-macos-arm64-f05645dc3b8f77a0.tar.gz",
		Bytes:    1221526,
		SHA256:   "8d71039a152699770d402d32f94925a0b9e00d50479c92689f3ed8d9ff5505b5",
	},
	"linux/amd64": {
		Platform: "linux/amd64",
		Backend:  "cuda",
		Filename: "strata-poly-linux-x64-cuda13-f05645dc3b8f77a0.tar.gz",
		URL:      "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.5/strata-poly-linux-x64-cuda13-f05645dc3b8f77a0.tar.gz",
		Bytes:    81212258,
		SHA256:   "780bf3d2314dae06e9f42d459e7dfe2a2e476a0459a766fc8ac2410932df98bc",
	},
	"windows/amd64": {
		Platform: "windows/amd64",
		Backend:  "cuda",
		Filename: "strata-poly-windows-x64-adf95bbb55348db7.zip",
		URL:      "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.5/strata-poly-windows-x64-adf95bbb55348db7.zip",
		Bytes:    81166456,
		SHA256:   "e019563d6945737b75228b6e04d5cde5a33730c7ebfbd791a0d8f368688f5724",
	},
}

func defaultPolystrataPrebuilt(platform string) (polystrataPrebuiltSpec, bool) {
	spec, ok := polystrataPinnedPrebuilts[strings.TrimSpace(platform)]
	return spec, ok
}

func polystrataPrebuiltArtifact(platform string) (EngineArtifact, bool) {
	spec, ok := defaultPolystrataPrebuilt(platform)
	if !ok {
		return EngineArtifact{}, false
	}
	return EngineArtifact{
		Role:     "engine",
		Label:    "strata-poly (" + PlatformLabel(platform) + ")",
		Version:  polystrataPinnedTag,
		Filename: spec.Filename,
		URL:      spec.URL,
		Bytes:    spec.Bytes,
		SHA256:   spec.SHA256,
	}, true
}

func parseGitHubAssetSHA256(digest string) string {
	trimmed := strings.TrimSpace(strings.ToLower(digest))
	if !strings.HasPrefix(trimmed, "sha256:") {
		return ""
	}
	hexPart := strings.TrimPrefix(trimmed, "sha256:")
	if len(hexPart) != 64 {
		return ""
	}
	for _, r := range hexPart {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return ""
		}
	}
	return hexPart
}

func isHex64(value string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(value))
	if len(trimmed) != 64 {
		return false
	}
	for _, r := range trimmed {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func matchPolystrataPrebuiltAsset(assets []remoteReleaseAsset, platform, backend string) (remoteReleaseAsset, bool) {
	plat := strings.TrimSpace(platform)
	normBackend := strings.ToLower(strings.TrimSpace(backend))
	if normBackend == "hip" || normBackend == "rocm" {
		// AMD HIP releases ship separate rdna1/2/3/4/igpu archives; avoid blind arch guessing.
		return remoteReleaseAsset{}, false
	}
	for _, a := range assets {
		name := strings.ToLower(strings.TrimSpace(a.Name))
		if name == "" {
			name = strings.ToLower(path.Base(strings.TrimSpace(a.URL)))
		}
		if !strings.HasPrefix(name, "strata-poly-") || strings.TrimSpace(a.URL) == "" {
			continue
		}
		switch plat {
		case "darwin/arm64":
			if strings.HasPrefix(name, "strata-poly-macos-arm64-") &&
				(strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")) {
				return a, true
			}
		case "linux/amd64":
			if strings.HasPrefix(name, "strata-poly-linux-x64-cuda") &&
				!strings.Contains(name, "-hip-") && !strings.Contains(name, "-rocm-") &&
				(strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")) {
				return a, true
			}
		case "windows/amd64":
			if strings.HasPrefix(name, "strata-poly-windows-x64-") &&
				!strings.Contains(name, "-hip-") && !strings.Contains(name, "-rocm-") &&
				strings.HasSuffix(name, ".zip") {
				return a, true
			}
		}
	}
	return remoteReleaseAsset{}, false
}

func remotePolystrataHasPrebuiltDigest(rel remoteEngineRelease, platform string) bool {
	asset, ok := matchPolystrataPrebuiltAsset(rel.Assets, platform, "")
	return ok && isHex64(asset.SHA256)
}

func detectPolystrataBackendFromSnapshot(snapshot json.RawMessage) string {
	if rec, ok := ParseStarterRecommendation(snapshot); ok {
		if rec.Engine == "polystrata" {
			if b := strings.ToLower(strings.TrimSpace(rec.Backend)); b == "metal" || b == "cuda" || b == "hip" {
				return b
			}
		}
		for _, alt := range rec.Alternatives {
			if alt.Engine == "polystrata" {
				if b := strings.ToLower(strings.TrimSpace(alt.Backend)); b == "metal" || b == "cuda" || b == "hip" {
					return b
				}
			}
		}
		if rec.GPU != nil {
			switch strings.ToLower(strings.TrimSpace(rec.GPU.Vendor)) {
			case "apple":
				return "metal"
			case "nvidia":
				return "cuda"
			case "amd":
				return "hip"
			}
		}
	}
	trimmed := bytes.TrimSpace(snapshot)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var doc struct {
		Hardware struct {
			Platform     string `json:"platform"`
			AppleSilicon bool   `json:"apple_silicon"`
			GPU          struct {
				Source  string `json:"source"`
				Devices []struct {
					Vendor            string `json:"vendor"`
					MetalSupported    bool   `json:"metal_supported"`
					ComputeCapability string `json:"compute_capability"`
				} `json:"devices"`
			} `json:"gpu"`
		} `json:"hardware"`
	}
	if json.Unmarshal(trimmed, &doc) != nil {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(doc.Hardware.Platform), "Darwin") && doc.Hardware.AppleSilicon {
		return "metal"
	}
	hasAMD := false
	for _, g := range doc.Hardware.GPU.Devices {
		vendor := strings.ToLower(strings.TrimSpace(g.Vendor))
		switch {
		case vendor == "apple" || g.MetalSupported:
			return "metal"
		case vendor == "nvidia" || (vendor == "" && (g.ComputeCapability != "" || strings.EqualFold(strings.TrimSpace(doc.Hardware.GPU.Source), "nvidia-smi"))):
			return "cuda"
		case vendor == "amd":
			hasAMD = true
		}
	}
	if hasAMD {
		return "hip"
	}
	return ""
}

func isRegularNonSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func existingPolystrataDataDir(dir string) string {
	for _, rel := range []string{
		filepath.Join(".inferyard-config", "polystrata", "settings.json"),
		filepath.Join(".inferyard-config", "PolyStrata", "settings.json"),
		"installation.json",
	} {
		candidate := filepath.Join(dir, rel)
		if !isRegularNonSymlink(candidate) {
			continue
		}
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var payload struct {
			DataDir string `json:"data_dir"`
		}
		if json.Unmarshal(raw, &payload) != nil {
			continue
		}
		trimmed := strings.TrimSpace(payload.DataDir)
		if trimmed != "" && filepath.IsAbs(trimmed) {
			return trimmed
		}
	}
	return ""
}

func isManagedPolystrataDir(root string, u UserSettings, dir, sourceURL string) bool {
	if sourceURL != polystrataDefaultSourceURL || len(u.EngineInstallations) == 0 {
		return false
	}
	leafInfo, err := os.Lstat(dir)
	if err != nil || !leafInfo.IsDir() || leafInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	canonicalRoot, err := canonical(root)
	if err != nil {
		canonicalRoot = filepath.Clean(root)
	}
	targetDir, err := canonical(dir)
	if err != nil {
		targetDir = filepath.Clean(dir)
	}
	if filepath.Dir(targetDir) != canonicalRoot {
		return false
	}
	registered := false
	for _, rawInst := range u.EngineInstallations {
		instPath, err := canonical(rawInst)
		if err != nil {
			instPath = filepath.Clean(rawInst)
		}
		if filepath.Dir(instPath) == targetDir {
			registered = true
			break
		}
	}
	if !registered {
		return false
	}
	dirInfo, err := os.Lstat(targetDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if !hasExtractedPolystrataFiles(targetDir) ||
		!isRegularNonSymlink(filepath.Join(targetDir, "installation.json")) {
		return false
	}
	receiptPath := filepath.Join(targetDir, ".inferyard-runtime.json")
	if !isRegularNonSymlink(receiptPath) {
		return false
	}
	rawReceipt, err := os.ReadFile(receiptPath)
	if err != nil {
		return false
	}
	var receipt struct {
		Definition    string `json:"definition"`
		Source        string `json:"source"`
		ArchiveSHA256 string `json:"archive_sha256"`
	}
	if json.Unmarshal(rawReceipt, &receipt) != nil {
		return false
	}
	return receipt.Definition == "polystrata-runtime.v1" &&
		receipt.Source == sourceURL &&
		receipt.ArchiveSHA256 == polystrataDefaultSourceSHA256
}

func existingManagedPolystrataDir(root string, u UserSettings, sourceURL string) (string, string, bool) {
	if sourceURL != polystrataDefaultSourceURL || len(u.EngineInstallations) == 0 {
		return "", "", false
	}
	for _, rawInst := range u.EngineInstallations {
		dir := filepath.Dir(rawInst)
		if !isManagedPolystrataDir(root, u, dir, sourceURL) {
			continue
		}
		canonicalDir, err := canonical(dir)
		if err != nil {
			canonicalDir = filepath.Clean(dir)
		}
		return filepath.Base(canonicalDir), canonicalDir, true
	}
	return "", "", false
}
