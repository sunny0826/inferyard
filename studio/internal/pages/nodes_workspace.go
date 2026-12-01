package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func nodeWorkspacePlaceholder(node core.NodeSnapshot) string {
	if nodeUsesWindowsPaths(node) {
		return `D:\InferYard`
	}
	return "/data/inferyard"
}

// renderNodeWorkspaceField edits where a remote node downloads engines and models.
func (s *viewState) renderNodeWorkspaceField(c *ui.Context, node core.NodeSnapshot) {
	t := tokens(c)
	current := strings.TrimSpace(node.Record.WorkspaceRoot)
	trimmed := strings.TrimSpace(s.nodes.configWorkspaceDraft)
	valid := nodeModelDirAbsolute(node, trimmed)
	validation := ""
	if trimmed != "" && !valid {
		validation = tr(c, "nodes.lib.path_absolute")
	}
	canSave := node.Online && !s.busy && valid && trimmed != current
	save := func() {
		if canSave {
			s.saveNodeWorkspace(node, trimmed)
		}
	}
	ui.Column(c.Key("node-workspace-field")).FillWidth().Gap(t.Density.Tight).Children(func() {
		monoFieldWithSubmit(c, tr(c, "nodes.config.workspace_label"), tr(c, "nodes.config.workspace_desc"),
			nodeWorkspacePlaceholder(node), validation, &s.nodes.configWorkspaceDraft, save)
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			if outlineButton(c, tr(c, "nodes.config.workspace_save")).Disabled(!canSave).Clicked() {
				save()
			}
		})
	})
}

func (s *viewState) saveNodeWorkspace(node core.NodeSnapshot, dir string) {
	set := s.nodes.setWorkspaceFn
	if set == nil && s.service != nil {
		set = s.service.SetNodeWorkspace
	}
	if set == nil {
		return
	}
	nodeID := node.Record.NodeID
	s.performRemoteAction("set-remote-workspace", func() (string, *core.ApiError) {
		roots, err := set(s.nodeContext(), nodeID, dir)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			s.syncNodeState()
			for i := range s.nodes.snapshots {
				record := &s.nodes.snapshots[i].Record
				if record.NodeID == nodeID {
					record.ModelsRoot, record.ExtraModelsRoots = roots.PrimaryRoot, roots.ExtraRoots
					record.WorkspaceRoot = roots.WorkspaceRoot
				}
			}
			if s.nodes.configNodeID == nodeID {
				s.nodes.configWorkspaceDraft = roots.WorkspaceRoot
			}
		})
		return l10n.TRf("nodes.config.workspace_saved", "node", nodeDisplayName(node), "path", roots.WorkspaceRoot), nil
	})
}
