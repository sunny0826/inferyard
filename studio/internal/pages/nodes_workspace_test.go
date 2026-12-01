package pages

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestNodeConfigSavesRemoteDownloadDirectory(t *testing.T) {
	s := remoteFormTestState("library", true)
	s.nodes.snapshots[0].Record.Platform = "windows/amd64"
	s.nodes.snapshots[0].Record.WorkspaceRoot = `C:\Users\me\.inferyard\node\workspace`
	updates := make(chan func(), 2)
	s.updateWindow = func(update func()) { updates <- update }
	var gotNode, gotDir string
	s.nodes.setWorkspaceFn = func(_ context.Context, id, dir string) (core.NodeModelRoots, *core.ApiError) {
		gotNode, gotDir = id, dir
		return core.NodeModelRoots{PrimaryRoot: dir + `\models`, WorkspaceRoot: dir}, nil
	}
	s.openNodeConfig("node-a")
	if s.nodes.configWorkspaceDraft != s.nodes.snapshots[0].Record.WorkspaceRoot {
		t.Fatalf("draft not seeded from node record: %q", s.nodes.configWorkspaceDraft)
	}
	tt := ui.NewTester(s.view, 1280, 1100)
	tt.Frame()
	save := l10n.TR("nodes.config.workspace_save")
	if el, ok := tt.AccessByRole(ui.RoleButton, save); !ok || !el.Disabled {
		t.Fatal("save enabled without a directory change")
	}
	s.nodes.configWorkspaceDraft = "relative"
	tt.Frame()
	if el, _ := tt.AccessByRole(ui.RoleButton, save); !el.Disabled {
		t.Fatal("save enabled for a relative Windows path")
	}
	s.nodes.configWorkspaceDraft = `D:\InferYard`
	tt.Frame()
	settleMotion(tt)
	click(t, tt, save)
	waitNodeViewUpdates(t, updates)
	record := s.nodes.snapshots[0].Record
	if gotNode != "node-a" || gotDir != `D:\InferYard` || record.WorkspaceRoot != `D:\InferYard` || record.ModelsRoot != `D:\InferYard\models` {
		t.Fatalf("workspace save routed incorrectly: node=%q dir=%q record=%+v", gotNode, gotDir, record)
	}
}
