package reporting

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	efManifestDef         = "engine_fit_manifest.v3"
	efLegacyV2ManifestDef = "engine_fit_manifest.v2"
	efCheckpointDef       = "engine_fit_checkpoint.v1"
)

var (
	efRunFiles        = []string{"plan.json", "run.json", "requests.json"}
	efComparisonFiles = []string{"comparison.json"}
	efStatuses        = []string{"completed", "failed", "cancelled", "invalid", "not_executed"}
	efStatusSet       = map[string]bool{
		"completed": true, "failed": true, "cancelled": true, "invalid": true, "not_executed": true,
	}
)

func efTrimTrailingSep(p string) string {
	for len(p) > 1 {
		last := p[len(p)-1]
		if last == '/' || (runtime.GOOS == "windows" && last == '\\') {
			if runtime.GOOS == "windows" && len(p) == 3 && p[1] == ':' {
				break
			}
			p = p[:len(p)-1]
			continue
		}
		break
	}
	return p
}

func efRequireDirectory(path string) (string, error) {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return "", evidence.NewEvidenceError("engine_fit_unsafe_directory")
	}
	trimmed := efTrimTrailingSep(path)
	info, err := os.Lstat(trimmed)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", evidence.NewEvidenceError("engine_fit_unsafe_directory")
	}
	return trimmed, nil
}

func efEntryPath(root, name string) (string, error) {
	p := evidence.JoinRaw(root, name)
	info, err := os.Lstat(p)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", evidence.NewEvidenceError("engine_fit_unsafe_file")
		}
	}
	return p, nil
}

func efReadEntry(ctx context.Context, root, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := efEntryPath(root, name)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_missing_file")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return raw, nil
}

func efManifestPresent(ctx context.Context, root string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	p := evidence.JoinRaw(root, "manifest.json")
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, evidence.NewEvidenceError("engine_fit_missing_file")
	}
	if !info.Mode().IsRegular() {
		return false, evidence.NewEvidenceError("engine_fit_unsafe_file")
	}
	return true, nil
}

func efDecodeJSONBytes(content []byte) (any, error) {
	if !utf8.Valid(content) || efHasLoneSurrogateEscape(content) {
		return nil, evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	val, err := canonicaljson.ParseStrict(content)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	return val, nil
}

// efHasLoneSurrogateEscape detects unpaired UTF-16 surrogate \uXXXX escapes in raw JSON strings.
// Go's encoding/json silently replaces lone surrogates with U+FFFD, whereas Python decode_json_bytes
// rejects them via strict UTF-8 re-encoding.
func efHasLoneSurrogateEscape(raw []byte) bool {
	inStr := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if !inStr {
			if b == '"' {
				inStr = true
			}
			continue
		}
		if b == '"' {
			inStr = false
			continue
		}
		if b != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			return false
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		code, ok := efParseHex4(raw, i+2)
		if !ok {
			i++
			continue
		}
		i += 5
		if code >= 0xDC00 && code <= 0xDFFF {
			return true
		}
		if code >= 0xD800 && code <= 0xDBFF {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return true
			}
			low, okLow := efParseHex4(raw, i+3)
			if !okLow || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 6
		}
	}
	return false
}

func efParseHex4(raw []byte, start int) (uint16, bool) {
	if start+4 > len(raw) {
		return 0, false
	}
	var out uint16
	for j := 0; j < 4; j++ {
		c := raw[start+j]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		out = (out << 4) | d
	}
	return out, true
}

func efLoadManifest(ctx context.Context, root string) (map[string]any, map[string][]byte, error) {
	content, err := efReadEntry(ctx, root, "manifest.json")
	if err != nil {
		return nil, nil, err
	}
	decoded, err := efDecodeJSONBytes(content)
	if err != nil {
		return nil, nil, err
	}
	manifest, err := efRequireFields(decoded, []string{"schema_version", "definition", "kind", "files"}, "manifest_fields")
	if err != nil {
		return nil, nil, err
	}
	kind, _ := manifest["kind"].(string)
	if err := efRequire(kind == "run" || kind == "comparison", "manifest_kind"); err != nil {
		return nil, nil, err
	}
	def, ok := manifest["definition"].(string)
	if !ok {
		return nil, nil, evidence.NewEvidenceError("engine_fit_manifest_definition")
	}
	if def != efManifestDef && def != efLegacyV2ManifestDef {
		return nil, nil, &evidence.UnsupportedFormatError{
			Artifact:        "engine-fit manifest",
			SavedVersion:    def,
			SupportedLabels: []string{efManifestDef},
			Message:         "unsupported_format",
		}
	}
	base := efComparisonFiles
	if kind == "run" {
		base = efRunFiles
	}
	names := make([]string, 0, len(base)+1)
	names = append(names, base...)
	if def == efLegacyV2ManifestDef {
		names = append(names, "report.html")
	}
	filesMap, err := efRequireFields(manifest["files"], names, "manifest_files")
	if err != nil {
		return nil, nil, err
	}
	for _, digest := range filesMap {
		if err := efRequire(efIsHex64(digest), "manifest_hash"); err != nil {
			return nil, nil, err
		}
	}
	blobs := make(map[string][]byte, len(names)+1)
	for _, name := range names {
		raw, err := efReadEntry(ctx, root, name)
		if err != nil {
			return nil, nil, err
		}
		blobs[name] = raw
	}
	for _, name := range names {
		if filesMap[name] != evidence.SHA256Bytes(blobs[name]) {
			return nil, nil, evidence.NewEvidenceError("engine_fit_hash_mismatch")
		}
	}
	if err := evidence.RequireCore(manifest, "engine-fit manifest"); err != nil {
		return nil, nil, err
	}
	blobs["manifest.json"] = content
	return manifest, blobs, nil
}
