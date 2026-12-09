//go:build windows

package remotenode

import "context"

func restrictPlatformCredentialACLs(
	ctx context.Context, root string, files []string, cfg savePairingConfig,
) error {
	return restrictWindowsCredentialACLs(ctx, root, files, cfg.runner, cfg.sid)
}
