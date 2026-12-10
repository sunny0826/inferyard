//go:build windows

package config

import "os"

func statDevIno(_ os.FileInfo) (uint64, uint64) {
	return 0, 0
}
