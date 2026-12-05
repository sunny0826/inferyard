package core

import "strings"

// EngineFamilyHomepageURL resolves the project homepage for an installed engine
// from the built-in catalog. llama.cpp forks (for example PrismML) resolve to their
// own repository so side-by-side builds keep distinct links.
func EngineFamilyHomepageURL(family, name, version, distribution string) string {
	return engineHomepageURL(DefaultEngineCatalog(), family, name, version, distribution)
}

func engineHomepageURL(catalog *EngineCatalogRegistry, family, name, version, distribution string) string {
	if catalog == nil {
		return ""
	}
	familyID := strings.ToLower(strings.TrimSpace(family))
	fam, ok := catalog.FamilyByID(familyID)
	if !ok {
		familyID = normalizeCatalogFamilyID(family, name)
		if familyID == "" {
			return ""
		}
		fam, ok = catalog.FamilyByID(familyID)
		if !ok {
			return ""
		}
	}
	if familyID == "llama-cpp" {
		if IsPrismLlamaEngine(name, version, distribution) {
			return "https://github.com/PrismML-Eng/llama.cpp"
		}
		return "https://github.com/ggml-org/llama.cpp"
	}
	return strings.TrimSpace(fam.HomepageURL)
}

// IsPrismLlamaEngine reports whether a llama.cpp build comes from the PrismML fork.
func IsPrismLlamaEngine(name, version, distribution string) bool {
	for _, sample := range []string{name, version, distribution} {
		if strings.Contains(strings.ToLower(sample), "prism") {
			return true
		}
	}
	return false
}
