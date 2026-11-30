package desktop

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

type TrayTunnelSummary struct {
	TunnelID  string
	NodeName  string
	ModelName string
	LocalURL  string
	OnCopy    func()
	OnClose   func()
}

func ProjectTrayTunnels(tunnels []remote.TunnelInfo, closeTunnel func(string) *core.ApiError) []TrayTunnelSummary {
	return projectTrayTunnelsWithClipboard(tunnels, closeTunnel, mygo.Clipboard.WriteText)
}

func projectTrayTunnelsWithClipboard(
	tunnels []remote.TunnelInfo,
	closeTunnel func(string) *core.ApiError,
	writeClipboard func(string),
) []TrayTunnelSummary {
	out := make([]TrayTunnelSummary, 0, len(tunnels))
	for _, tunnel := range tunnels {
		tunnel := tunnel
		item := TrayTunnelSummary{
			TunnelID:  tunnel.TunnelID,
			NodeName:  tunnel.NodeName,
			ModelName: tunnel.ModelName,
			LocalURL:  tunnel.LocalURL,
		}
		if writeClipboard != nil && tunnel.LocalURL != "" {
			item.OnCopy = func() { writeClipboard(tunnel.LocalURL) }
		}
		if closeTunnel != nil {
			item.OnClose = func() { _ = closeTunnel(tunnel.TunnelID) }
		}
		out = append(out, item)
	}
	return out
}

func appendTrayTunnelItems(items []*mygo.MenuItem, tunnels []TrayTunnelSummary) []*mygo.MenuItem {
	if len(tunnels) == 0 {
		return items
	}
	if len(items) > 0 {
		items = append(items, mygo.Separator())
	}
	for _, tunnel := range tunnels {
		tunnel := tunnel
		label := trayTunnelLabel(tunnel)
		sub := make([]*mygo.MenuItem, 0, 2)
		if tunnel.OnCopy != nil && tunnel.LocalURL != "" {
			copyFn := tunnel.OnCopy
			sub = append(sub, &mygo.MenuItem{
				Label: l10n.TRf("nodes.tray.copy", "url", tunnel.LocalURL),
				Click: func(*mygo.MenuItem, *mygo.Window) { copyFn() },
			})
		}
		if tunnel.OnClose != nil {
			closeFn := tunnel.OnClose
			sub = append(sub, &mygo.MenuItem{
				Label: l10n.TR("nodes.tray.close_mapping"),
				Click: func(*mygo.MenuItem, *mygo.Window) { closeFn() },
			})
		}
		item := &mygo.MenuItem{
			Icon:     trayMenuDotIcon(trayColorActive),
			Label:    label,
			Subtitle: tunnel.LocalURL,
			Disabled: len(sub) == 0,
		}
		if len(sub) > 0 {
			item.Submenu = sub
		}
		items = append(items, item)
	}
	return items
}

func trayTunnelLabel(tunnel TrayTunnelSummary) string {
	model := strings.TrimSpace(tunnel.ModelName)
	node := strings.TrimSpace(tunnel.NodeName)
	if model != "" && node != "" {
		return l10n.TRf("nodes.tray.label_with_node", "model", model, "node", node)
	}
	if model != "" {
		return model
	}
	if node != "" {
		return node
	}
	return strings.TrimSpace(tunnel.LocalURL)
}

func trayTunnelTooltip(tunnels []TrayTunnelSummary) string {
	if len(tunnels) == 0 {
		return ""
	}
	parts := make([]string, 0, len(tunnels))
	for _, tunnel := range tunnels {
		parts = append(parts, fmt.Sprintf("%s %s", trayTunnelLabel(tunnel), tunnel.LocalURL))
	}
	return strings.Join(parts, "\n")
}
