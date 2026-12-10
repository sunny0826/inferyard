package mygol10n

import (
	"fmt"
	"testing/fstest"

	mygoi18n "github.com/egoist/mygo/i18n"
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"inferyard/studio/internal/l10n"
)

var catalog *mygoi18n.Catalog

func init() {
	files, err := l10n.BuildLocaleJSONMap()
	if err != nil {
		panic(fmt.Sprintf("mygol10n: build locale map: %v", err))
	}
	memFS := make(fstest.MapFS, len(files))
	for name, data := range files {
		memFS[name] = &fstest.MapFile{Data: data}
	}
	cat, err := mygoi18n.NewCatalog(memFS, l10n.LanguageEn)
	if err != nil {
		panic(fmt.Sprintf("mygol10n: new catalog: %v", err))
	}
	catalog = cat
	mygoi18n.Register(catalog)
	l10n.SetLocaleProvider(mygoi18n.Locale)
}

// Catalog returns the registered MyGo i18n catalog for GUI consumers and tests.
func Catalog() *mygoi18n.Catalog {
	return catalog
}
