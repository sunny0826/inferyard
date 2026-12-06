package core

import "strings"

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

func IsPrismLlamaEngine(name, version, distribution string) bool {
	for _, sample := range []string{name, version, distribution} {
		if strings.Contains(strings.ToLower(sample), "prism") {
			return true
		}
	}
	return false
}
