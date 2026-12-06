package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func (s *viewState) sidebarTunnelRow(c *ui.Context) {
	tunnels := s.nodes.tunnels
	if len(tunnels) == 0 {
		return
	}
	label := trf(c, "nodes.tunnels.status", "count", len(tunnels))
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-tunnel-status", label: label, ariaLabel: label,
		badgeText: fmt.Sprintf("%d", len(tunnels)), kind: stateActive, highlight: true, progress: -1,
		leading: func() {
			components.Icon(c, remixicon.Link).Size(15, 15).TextColor(stateColor(c, stateActive)).Role(ui.RoleNone)
		},
		open: &s.nodes.tunnelsOpen,
		pop: func(close func()) {
			ui.Column(c).FillWidth().Gap(tokens(c).Density.Row).Children(func() {
				heading(c, tr(c, "nodes.tunnels.title"), 3)
				for _, tunnel := range tunnels {
					s.tunnelRow(c, tunnel)
				}
			})
		},
	})
}

func (s *viewState) tunnelRow(c *ui.Context, tunnel remote.TunnelInfo) {
	t := tokens(c)
	applyMaterial(c, ui.Row(c.Key("tunnel-"+tunnel.TunnelID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Control), materialSunken).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, tunnel.NodeName+" · "+tunnel.ModelName).Bold().FontSize(t.Type.Caption).SingleLine()
			line := fmt.Sprintf(":%d → %s", tunnel.RemotePort, tunnel.LocalURL)
			urlEl := ui.Text(c, line).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).
				SingleLine().TruncateMiddle().Selectable()
			studioTooltipIfTruncated(c, urlEl, line, line, t.Type.Caption, false)
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
			if outlineIconButton(c, remixicon.Copy, tr(c, "nodes.tunnels.copy")).Label(tr(c, "nodes.tunnels.copy") + " · " + tunnel.ModelName).Clicked() {
				s.copyTunnelEndpoint(c, tunnel.LocalURL)
			}
			if outlineIconButton(c, remixicon.Unlink, tr(c, "nodes.tunnels.close")).Label(tr(c, "nodes.tunnels.close") + " · " + tunnel.ModelName).Clicked() {
				s.closeTunnel(tunnel.TunnelID)
			}
		})
	})
}

func (s *viewState) copyTunnelEndpoint(c *ui.Context, endpoint string) {
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "nodes.tunnels.copied_preview"))
		return
	}
	c.WriteClipboardThen(endpoint, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("nodes.tunnels.copy_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("nodes.tunnels.copied"))
	})
}

func (s *viewState) remoteTunnelBar(c *ui.Context, nodeID string, serviceID string, port int) {
	t := tokens(c)
	tunnel := s.tunnelForService(nodeID, serviceID)
	enabled := tunnel != nil
	before := enabled
	nodeOnline := true
	if node, ok := s.findNode(nodeID); ok {
		nodeOnline = node.Online
	}
	disabled := !nodeOnline || s.busy
	disabledReason := ""
	if !nodeOnline {
		disabledReason = tr(c, "nodes.remote.offline")
	}
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Row).Padding(t.Density.Row, t.Density.Stack).
		Radius(t.Radius.Inset), materialSunken).Children(func() {
		labeledSwitchRowDisabled(c, tr(c, "nodes.tunnels.map_action"), tr(c, "nodes.tunnels.disabled_desc"), tr(c, "nodes.tunnels.map_action"), disabledReason, &enabled, disabled)
		collapseReveal(c, "remote-tunnel-url-"+nodeID+"-"+serviceID, tunnel != nil, 0, func() {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
				Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Control), materialControl).Children(func() {
				urlEl := ui.Text(c, tunnel.LocalURL).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Selectable()
				studioTooltipIfTruncated(c, urlEl, tunnel.LocalURL, tunnel.LocalURL, t.Type.Caption, false)
				if outlineIconButton(c, remixicon.Copy, tr(c, "nodes.tunnels.copy")).Clicked() {
					s.copyTunnelEndpoint(c, tunnel.LocalURL)
				}
			})
		})
	})
	if enabled == before {
		return
	}
	if enabled {
		for _, node := range s.nodes.snapshots {
			if node.Record.NodeID != nodeID {
				continue
			}
			for _, service := range node.Services {
				if service.ServiceID == serviceID {
					s.openServiceTunnel(node, service)
					return
				}
			}
		}
		return
	}
	if tunnel != nil {
		s.closeTunnel(tunnel.TunnelID)
	}
	_ = port
}
