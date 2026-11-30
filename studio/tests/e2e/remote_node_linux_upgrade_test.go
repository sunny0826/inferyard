package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func (r *linuxRealRun) target() string { return strings.TrimSpace(os.Getenv("INFERYARD_LINUX_UPGRADE_TARGET")) }

func (r *linuxRealRun) withHubVersion(version string, fn func()) {
	previous := core.Version
	core.Version = version
	defer func() { core.Version = previous }()
	fn()
}

func (r *linuxRealRun) pingVersion(stage string) string {
	peer, ok := r.hub.Peer(r.nodeID)
	if !ok {
		r.fail("%s: node peer not connected", stage)
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var ping struct {
		OK         bool   `json:"ok"`
		CLIVersion string `json:"cli_version"`
	}
	if err := peer.Call(ctx, remote.MethodNodePing, struct{}{}, &ping); err != nil {
		r.fail("%s: node.ping failed: %v", stage, err)
		return ""
	}
	version := strings.TrimPrefix(strings.TrimSpace(ping.CLIVersion), "v")
	r.record(stage, map[string]any{"ok": ping.OK, "cli_version": version})
	if !ping.OK || version == "" {
		r.fail("%s: invalid node.ping response ok=%t cli_version=%q", stage, ping.OK, version)
		return ""
	}
	return version
}

func (r *linuxRealRun) assertRemotePathAbsent(stage, remotePath, kind string) {
	ctx, cancel := r.cleanupContext()
	apiErr := r.svc.DeleteNodeAsset(ctx, r.nodeID, remotePath, kind)
	cancel()
	r.record(stage, map[string]any{"path": remotePath, "error": apiErr})
	if apiErr == nil {
		r.fail("%s: path %q still existed on remote node and was deleted by probe", stage, remotePath)
		return
	}
	if !strings.Contains(apiErr.Message, "asset_delete_not_found") && apiErr.Code != "asset_delete_not_found" {
		r.fail("%s: path %q probe got %+v, want asset_delete_not_found", stage, remotePath, apiErr)
	}
}

func (r *linuxRealRun) expectUpgradeError(stage, version, code, wantVersion string) {
	if wantVersion == "" {
		r.fail("%s: missing expected pre-upgrade version", stage)
		return
	}
	r.withHubVersion(version, func() {
		_, apiErr := r.svc.UpgradeNode(context.Background(), r.nodeID)
		r.record(stage, apiErr)
		if apiErr == nil || apiErr.Code != code {
			r.fail("%s: want %s, got %+v", stage, code, apiErr)
		}
	})
	if got := r.pingVersion(stage + "_ping"); got != wantVersion {
		r.fail("%s: ping version=%q, want unchanged %q", stage, got, wantVersion)
	}
}

func (r *linuxRealRun) upgrade() {
	target := r.target()
	if target == "" {
		r.fail("INFERYARD_LINUX_UPGRADE_TARGET is required for the upgrade stage")
		return
	}
	r.withHubVersion(target, func() {
		started := time.Now()
		record, apiErr := r.svc.UpgradeNode(context.Background(), r.nodeID)
		r.record("upgrade", map[string]any{"record": record, "error": apiErr, "seconds": int(time.Since(started).Seconds())})
		if apiErr != nil || strings.TrimPrefix(record.CLIVersion, "v") != target {
			r.fail("upgrade to %s: record=%+v err=%+v", target, record, apiErr)
		}
	})
	if got := r.pingVersion("ping_after_upgrade"); got != target {
		r.fail("post-upgrade ping version=%q, want %q", got, target)
	}
}

func (r *linuxRealRun) assetDescriptors(stage string) []string {
	reg := r.recordAssets(stage)
	var items []string
	for _, e := range reg.Engines {
		items = append(items, fmt.Sprintf("engine:%s|path=%s|delete=%s|mode=%s", e.Name, e.Path, e.DeletePath, e.InstallMode))
	}
	for _, m := range reg.Models {
		items = append(items, fmt.Sprintf("model:%s|path=%s|delete=%s|avail=%t", m.Name, m.Path, m.DeletePath, m.Available))
	}
	slices.Sort(items)
	return items
}

func (r *linuxRealRun) deleteAssets() {
	if !r.isIsolatedPath(r.modelsRoot) {
		r.fail("refusing full delete on non-isolated node primary model root=%q (want prefix %q)", r.modelsRoot, r.isolatedPrefix())
		return
	}
	reg := r.recordAssets("assets_before_delete")
	ctx := context.Background()
	type deletedItem struct{ path, kind string }
	var deleted []deletedItem
	for _, e := range reg.Engines {
		if !r.isIsolatedPath(e.DeletePath) {
			r.fail("refusing to delete non-isolated engine %s at %q", e.Name, e.DeletePath)
			return
		}
		if apiErr := r.svc.DeleteNodeAsset(ctx, r.nodeID, e.DeletePath, "engine"); apiErr != nil {
			r.fail("delete engine %s: %+v", e.Name, apiErr)
		} else {
			deleted = append(deleted, deletedItem{path: e.DeletePath, kind: "engine"})
		}
	}
	for _, m := range reg.Models {
		target := m.DeletePath
		if target == "" {
			target = m.Path
		}
		if !r.isIsolatedPath(target) {
			r.fail("refusing to delete non-isolated model %s at %q", m.Name, target)
			return
		}
		if apiErr := r.svc.DeleteNodeAsset(ctx, r.nodeID, target, "model"); apiErr != nil {
			r.fail("delete model %s: %+v", m.Name, apiErr)
		} else {
			deleted = append(deleted, deletedItem{path: target, kind: "model"})
		}
	}
	if left := r.recordAssets("assets_after_delete"); len(left.Engines) > 0 || len(left.Models) > 0 {
		r.fail("assets left after delete: engines=%d models=%d", len(left.Engines), len(left.Models))
	}
	for i, item := range deleted {
		r.assertRemotePathAbsent(fmt.Sprintf("delete_disk_check_%d", i), item.path, item.kind)
	}
	if afterSnap, err := r.svc.Node(r.nodeID); err == nil && len(afterSnap.Record.CachedAssetsSnapshot) > 0 {
		var assets struct {
			Roots []struct {
				Path           string `json:"path"`
				Kind           string `json:"kind"`
				DiskUsageBytes int64  `json:"disk_usage_bytes"`
			} `json:"roots"`
		}
		if json.Unmarshal(afterSnap.Record.CachedAssetsSnapshot, &assets) == nil {
			for _, root := range assets.Roots {
				if root.DiskUsageBytes != 0 {
					r.fail("root %s (%s) still reports disk_usage_bytes=%d after delete", root.Kind, root.Path, root.DiskUsageBytes)
				}
			}
		}
	}
}
