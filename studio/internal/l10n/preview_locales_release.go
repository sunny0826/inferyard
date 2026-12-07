//go:build !ui_debug || release

package l10n

import "io/fs"

var previewLocaleFiles fs.FS
