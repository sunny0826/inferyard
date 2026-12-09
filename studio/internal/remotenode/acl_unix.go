//go:build !windows

package remotenode

import (
	"context"
	"os"
)

func restrictPlatformDirACL(_ context.Context, root string, _ *savePairingConfig) error {
	return os.Chmod(root, 0o700)
}

func restrictPlatformFileACLs(_ context.Context, files []string, _ savePairingConfig) error {
	for _, p := range files {
		if err := os.Chmod(p, 0o600); err != nil {
			return err
		}
	}
	return nil
}
