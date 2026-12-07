//go:build ui_debug && !release

package l10n

import (
	"embed"
	"io/fs"
)

//go:embed locales/preview/*.json
var embeddedPreviewLocaleFiles embed.FS

var previewLocaleFiles fs.FS = embeddedPreviewLocaleFiles
