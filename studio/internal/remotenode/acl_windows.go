//go:build windows

package remotenode

import "context"

func restrictPlatformDirACL(ctx context.Context, root string, cfg *savePairingConfig) error {
	return restrictWindowsDirACL(ctx, root, cfg)
}

func restrictPlatformFileACLs(ctx context.Context, files []string, cfg savePairingConfig) error {
	return restrictWindowsFileACLs(ctx, files, cfg)
}
