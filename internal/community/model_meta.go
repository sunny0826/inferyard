package community

import (
	"regexp"
	"strings"
	"unicode"
)

type modelDescription struct {
	title        string
	quantization string
	publisher    string
}

var (
	modelFileExts = []string{".gguf", ".strata", ".safetensors", ".bin", ".mlx"}
	quantTokenRe  = regexp.MustCompile(`(?i)(?:^|[-_.\s/])((?:UD-)?I?Q\d+(?:_[A-Z0-9]+)*|MXFP4(?:-Q\d+)?|PT?Q\d+(?:_\d+)?|\d+-?bit|BF16|F16)(?:$|[-_.\s/])`)
	repoRefRe     = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*/[\w.-]+$`)
)

func trimModelExt(base string) string {
	lower := strings.ToLower(base)
	for _, ext := range modelFileExts {
		if strings.HasSuffix(lower, ext) && len(base) > len(ext) {
			return base[:len(base)-len(ext)]
		}
	}
	return base
}

func hasDigit(s string) bool {
	return strings.IndexFunc(s, unicode.IsDigit) >= 0
}

// A bare tier directory such as ".../Qwen4-35B-A3B/Balanced" names the variant, not the model,
// so the parent directory is kept to make the label identifiable.
func modelLabel(raw string) string {
	norm := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"), "/")
	parts := strings.Split(norm, "/")
	base := trimModelExt(parts[len(parts)-1])
	if !hasDigit(base) && len(parts) > 1 {
		if parent := trimModelExt(parts[len(parts)-2]); hasDigit(parent) {
			return parent + " " + base
		}
	}
	return base
}

func describeModel(candidates []string) modelDescription {
	var desc modelDescription
	for _, raw := range candidates {
		text := strings.TrimSpace(raw)
		if text == "" || strings.EqualFold(text, "local") {
			continue
		}
		label := modelLabel(text)
		if better(label, desc.title) {
			desc.title = label
		}
		if desc.quantization == "" {
			if m := quantTokenRe.FindStringSubmatch(portableBase(text)); m != nil {
				desc.quantization = normalizeQuantToken(m[1])
			}
		}
		if desc.publisher == "" && repoRefRe.MatchString(text) {
			desc.publisher, _, _ = strings.Cut(text, "/")
		}
	}
	desc.title = truncateRunes(desc.title, 160)
	desc.quantization = truncateRunes(desc.quantization, 64)
	desc.publisher = truncateRunes(desc.publisher, 120)
	return desc
}

func better(candidate, current string) bool {
	if candidate == "" {
		return false
	}
	if current == "" {
		return true
	}
	if hasDigit(candidate) != hasDigit(current) {
		return hasDigit(candidate)
	}
	return len([]rune(candidate)) > len([]rune(current))
}

func normalizeQuantToken(tok string) string {
	lower := strings.ToLower(tok)
	if strings.HasSuffix(lower, "bit") {
		return strings.ReplaceAll(lower, "-", "")
	}
	return strings.ToUpper(tok)
}
