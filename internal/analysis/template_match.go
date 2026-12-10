package analysis

import (
	"strings"
	"unicode/utf8"

	"inferyard/internal/evidence"
)

// PrismTemplateProfile is the pinned Prism lexer template binding profile ID
// matching cli/src/inferyard/contracts/engine_profiles.py.
const PrismTemplateProfile = "prism.adfffbe41.lexer_source.v1"

// PrismSource normalizes line endings and strips a single trailing newline
// matching Prism llama-server's chat template lexer normalization.
func PrismSource(source string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	if strings.HasSuffix(source, "\n") {
		return norm[:len(norm)-1]
	}
	return norm
}

// MatchesTemplate checks whether the service-reported chat template matches
// the frozen model template SHA-256 directly or through a verified Prism binding.
func MatchesTemplate(model, properties, binding map[string]any) bool {
	if model == nil || properties == nil {
		return false
	}
	templateSHA, ok := model["template_sha256"].(string)
	if !ok {
		return false
	}
	service, ok := properties["chat_template"].(string)
	if !ok || !utf8.ValidString(service) {
		return false
	}
	if binding == nil {
		return evidence.SHA256Bytes([]byte(service)) == templateSHA
	}
	buildInfo, ok := properties["build_info"].(string)
	if !ok || buildInfo == "" {
		return false
	}
	profile, okP := binding["profile"].(string)
	source, okS := binding["source"].(string)
	if len(binding) != 2 || !okP || !okS || profile != PrismTemplateProfile || !utf8.ValidString(source) {
		return false
	}
	if evidence.SHA256Bytes([]byte(source)) != templateSHA {
		return false
	}
	return PrismSource(source) == service || (buildInfo != evidence.PrismBuild && source == service)
}
