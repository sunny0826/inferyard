package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestNodeSwitcherPopoverAlignsColumnsAndAvoidsDuplicateLocalLabel(t *testing.T) {
	previous := core.Version
	core.Version = "0.0.27"
	t.Cleanup(func() { core.Version = previous })

	latency := 6
	s := readyState("library")
	s.nodes.activeID = core.LocalNodeID
	s.nodes.snapshots = []core.NodeSnapshot{
		{
			Record: core.NodeRecord{
				NodeID:          core.LocalNodeID,
				OS:              "darwin",
				Platform:        "darwin/arm64",
				HardwareSummary: "Apple M4 · 16GB RAM",
				CLIVersion:      "0.0.27",
			},
			Online: true,
		},
		{
			Record: core.NodeRecord{
				NodeID:          "node-omarchy",
				DisplayName:     "omarchy",
				OS:              "linux",
				Platform:        "linux/amd64",
				HardwareSummary: "NVIDIA GeForce MX550 2GB · 39GB RAM",
				CLIVersion:      "0.0.27",
			},
			Online:    true,
			LatencyMS: &latency,
		},
	}
	s.nodes.reportsLoaded = true

	tt := ui.NewTester(s.view, 1280, 1100)
	tt.Frame()
	click(t, tt, l10n.TR("nodes.switcher.list_aria"))
	tt.Frame()
	settleMotion(tt)

	localName := l10n.TR("nodes.role.local")
	countText := func(target string) int {
		count := 0
		for _, txt := range tt.Texts() {
			if txt == target {
				count++
			}
		}
		return count
	}
	// Once on the sidebar trigger card and once as the local row title; must not repeat in the status column.
	if got := countText(localName); got != 2 {
		t.Fatalf("expected %q to appear 2 times (trigger + row title), got %d in %v", localName, got, tt.Texts())
	}

	assertRectAligned := func(label string, a, b ui.Rect) {
		t.Helper()
		if a.X != b.X || a.W != b.W {
			t.Fatalf("%s misaligned between rows: local=%+v remote=%+v", label, a, b)
		}
	}
	findRequired := func(label string) ui.Rect {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing element %q", label)
		}
		return rect
	}

	localSel := findRequired(l10n.TR("nodes.action.switch") + " · " + localName)
	remoteSel := findRequired(l10n.TR("nodes.action.switch") + " · omarchy")
	assertRectAligned("selectBtn", localSel, remoteSel)
	assertRectAligned("checkBtn",
		findRequired(l10n.TR("nodes.action.check")+" · "+localName),
		findRequired(l10n.TR("nodes.action.check")+" · omarchy"),
	)
	assertRectAligned("configBtn",
		findRequired(l10n.TR("nodes.action.config")+" · "+localName),
		findRequired(l10n.TR("nodes.action.config")+" · omarchy"),
	)
	remoteName := findRequired("omarchy")
	remoteHW := findRequired("NVIDIA GeForce MX550 2GB · 39GB RAM")
	if remoteHW.X <= remoteName.X {
		t.Fatalf("expected remote GPU icon before hardware text: remoteName=%+v remoteHW=%+v", remoteName, remoteHW)
	}
	latencyRect := findRequired(l10n.TRf("nodes.status.latency_short", "ms", latency))
	if latencyRect.X <= remoteName.X+remoteName.W || latencyRect.X >= remoteName.X+remoteName.W+24 {
		t.Fatalf("expected latency adjacent to remote name: remoteName=%+v latency=%+v", remoteName, latencyRect)
	}
	addLabel := l10n.TR("nodes.switcher.add")
	if _, ok := tt.AccessByRole(ui.RoleButton, addLabel); !ok {
		t.Fatalf("missing accessible footer button %q", addLabel)
	}
	addText := findRequired(addLabel)

	// Switch active node to remote so local title & hardware appear exclusively inside the popover,
	// confirming local subtitle aligns with the machine-name column and footer text without a duplicate Apple icon.
	s.nodes.activeID = "node-omarchy"
	tt.Frame()
	localHW := findRequired("Apple M4 · 16GB RAM")
	localTitle := findRequired(localName)
	if localTitle.X != localHW.X || localTitle.X != remoteName.X || localTitle.X != addText.X {
		t.Fatalf("popover text left edges misaligned: localTitle=%+v localHW=%+v remoteName=%+v addText=%+v",
			localTitle, localHW, remoteName, addText)
	}
	s.nodes.activeID = core.LocalNodeID
	tt.Frame()

	// Renamed local node keeps its role tag, and an outdated remote node's upgrade button keeps all rows aligned.
	s.nodes.snapshots[0].Record.DisplayName = "Desk Mac"
	s.nodes.snapshots[1].Record.CLIVersion = "0.0.26"
	tt.Frame()
	if !tt.HasText(localName) {
		t.Fatalf("renamed local node should still display %q role label in popover", localName)
	}
	assertRectAligned("selectBtn(with upgrade)",
		findRequired(l10n.TR("nodes.action.switch")+" · Desk Mac"),
		findRequired(l10n.TR("nodes.action.switch")+" · omarchy"),
	)
	assertRectAligned("checkBtn(with upgrade)",
		findRequired(l10n.TR("nodes.action.check")+" · Desk Mac"),
		findRequired(l10n.TR("nodes.action.check")+" · omarchy"),
	)
	assertRectAligned("configBtn(with upgrade)",
		findRequired(l10n.TR("nodes.action.config")+" · Desk Mac"),
		findRequired(l10n.TR("nodes.action.config")+" · omarchy"),
	)

	// Single-node popover (local selected) keeps local title, local hardware, and add text aligned without duplicate label.
	s.nodes.snapshots = s.nodes.snapshots[:1]
	s.nodes.snapshots[0].Record.DisplayName = ""
	s.nodes.activeID = core.LocalNodeID
	tt.Frame()
	if got := countText(localName); got != 2 {
		t.Fatalf("single-node popover expected %q to appear 2 times (trigger + row title), got %d in %v", localName, got, tt.Texts())
	}
	singleTT := ui.NewTester(func(c *ui.Context) {
		panel := ui.Box(c).Width(c.Theme().Space(112))
		popoverBody(c, panel, func() {
			s.renderNodeSwitcherPopoverBody(c, s.nodes.snapshots, core.LocalNodeID)
		})
	}, 600, 500)
	singleTT.Frame()
	singleCount := 0
	for _, txt := range singleTT.Texts() {
		if txt == localName {
			singleCount++
		}
	}
	if singleCount != 1 {
		t.Fatalf("single-node popover body expected %q once, got %d in %v", localName, singleCount, singleTT.Texts())
	}
	singleTitle, ok := singleTT.Find(localName)
	if !ok {
		t.Fatalf("missing single-node local title %q", localName)
	}
	singleHW, ok := singleTT.Find("Apple M4 · 16GB RAM")
	if !ok {
		t.Fatal("missing single-node local hardware text")
	}
	singleAdd, ok := singleTT.Find(addLabel)
	if !ok {
		t.Fatalf("missing single-node add text %q", addLabel)
	}
	if singleTitle.X != singleHW.X || singleTitle.X != singleAdd.X {
		t.Fatalf("single-node popover misaligned: title=%+v hw=%+v add=%+v", singleTitle, singleHW, singleAdd)
	}
}
