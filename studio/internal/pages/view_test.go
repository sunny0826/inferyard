package pages

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestMain(m *testing.M) {
	if os.Getenv("MYGO_LOCALE") == "" {
		_ = os.Setenv("MYGO_LOCALE", l10n.LanguageZhHans)
	}
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	code := m.Run()
	restore()
	os.Exit(code)
}

func ptr[T any](v T) *T { return &v }

// testUI constructs a headless tester with ReduceMotion and instant motion so
// functional UI tests settle in one frame without software-rasterizing entrance
// fades, recede blur, or continuous dot-matrix loops. Motion/animation tests
// call ui.NewTester directly.
func testUI(view func(*ui.Context), width, height int) *ui.Tester {
	return ui.NewTesterWith(func(c *ui.Context) {
		prev := motionInstant
		motionInstant = true
		defer func() { motionInstant = prev }()
		view(c)
	}, width, height, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
}

// settleMotion lets entrances finish on the Tester's still clock before a
// test clicks or measures inside a surface that just opened.
func settleMotion(tt *ui.Tester) { tt.Advance(time.Second) }

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func testState() viewState {
	return viewState{
		selected: "dashboard", loaded: true, settingsLoaded: true, denied: map[string]bool{},
		ready: core.Readiness{
			CLI:       core.InferyardProbe{Status: "ok", Version: ptr("1.0")},
			Workspace: core.DirectoryReadiness{Initialized: true},
			Results:   core.DirectoryReadiness{Exists: true},
			Models:    core.DirectoryReadiness{Exists: true},
		},
		progress: &inferyard.WorkspaceProgress{
			NextAction: "bind",
			Bundles: []inferyard.BundleProgress{
				{Bundle: "zh-core", Phase: "run_complete", BoundPath: ptr("/w/bound/zh-core-1")},
				{Bundle: "zh-svg-pelican", Phase: "bound_missing"},
			},
		},
	}
}

func readyState(selected string) *viewState {
	return &viewState{
		selected: selected, loaded: true, denied: map[string]bool{},
		ready: core.Readiness{
			CLI:       core.InferyardProbe{Status: "ok"},
			Workspace: core.DirectoryReadiness{Initialized: true},
			Results:   core.DirectoryReadiness{Exists: true},
			Models:    core.DirectoryReadiness{Exists: true},
		},
	}
}
