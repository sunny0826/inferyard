package core

import "strings"

// EngineFamilyHomepageURL resolves the project homepage for an installed engine
// from the built-in catalog. llama.cpp forks (for example PrismML) resolve to their
// own repository so side-by-side builds keep distinct links.
func EngineFamilyHomepageURL(family, name, version, distribution string) string {
	familyID := normalizeCatalogFamilyID(family, name)
	if familyID == "" {
		return ""
	}
	fam, ok := DefaultEngineCatalog().FamilyByID(familyID)
	if !ok {
		return ""
	}
	if familyID == "llama-cpp" {
		if isPrismLlamaEngine(name, version, distribution) {
			return "https://github.com/PrismML-Eng/llama.cpp"
		}
		return "https://github.com/ggml-org/llama.cpp"
	}
	return strings.TrimSpace(fam.HomepageURL)
}

func isPrismLlamaEngine(name, version, distribution string) bool {
	for _, sample := range []string{name, version, distribution} {
		if strings.Contains(strings.ToLower(sample), "prism") {
			return true
		}
	}
	return false
}
