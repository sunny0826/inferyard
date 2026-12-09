//go:build !windows

package remotenode

import (
	"context"
	"os"
)

func restrictPlatformCredentialACLs(
	_ context.Context, root string, files []string, _ savePairingConfig,
) error {
	if err := os.Chmod(root, 0o700); err != nil {
		return err
	}
	for _, p := range files {
		if err := os.Chmod(p, 0o600); err != nil {
			return err
		}
	}
	return nil
}
