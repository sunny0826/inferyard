//go:build ui_debug && !release

package pages

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func previewSceneZhLabel(labelKey string) string {
	return l10n.T(l10n.LanguageZhHans, labelKey)
}

func isolatePreviewHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	return home
}

func assertPreviewHomeClean(t *testing.T, home string) {
	t.Helper()
	var mygoFontCache string
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		mygoFontCache = filepath.Join(cacheDir, "mygo", "fonts")
	}
	var files []string
	if err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if mygoFontCache != "" && path == mygoFontCache {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("preview mode wrote real files: %v", files)
	}
}

func previewTester(p *previewSession, width, height int) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		c.SetTheme(p.themeFor(c))
		opts := p.shellOptions()
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(205).Shrink(0).FillHeight().Children(func() {
				p.left(c)
				if opts.LeftHeader != nil {
					ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
						AlignItems(ui.Center).Padding(6, 8, 6, 16).Children(func() {
						ui.Spacer(c)
						opts.LeftHeader(c)
					})
				}
			})
			ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
				p.content(c)
				if opts.ContentTitle != nil {
					ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
						AlignItems(ui.Center).Padding(6, 16, 6, 16).Children(func() {
						opts.ContentTitle(c)
					})
				}
			})
		})
	}, width, height)
}

func previewSceneIndex(t *testing.T, label string) int {
	t.Helper()
	for i, scene := range previewScenes {
		if previewSceneZhLabel(scene.labelKey) == label {
			return i
		}
	}
	t.Fatal("unknown scene", label)
	return -1
}

func TestPreviewOutOfBandActionsStayInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	p.loadScene(previewSceneIndex(t, "测评 · 待运行"))
	s := p.state
	s.work(func() (string, *core.ApiError) { t.Fatal("preview executed closure"); return "", nil })
	s.startEngine()
	s.executeBinding("unused", nil)
	s.bindDiscovered(42, "http://127.0.0.1:48857")
	s.retryBenchmark()
	s.refresh(true)
	s.refreshAction()
	p.advance(20 * time.Second)
	if command, err := s.bindCommand("42", "http://127.0.0.1:48857"); command != "" || err != nil {
		t.Fatal(command, err)
	}
	if s.service != nil || s.taskCancel != nil {
		t.Fatal("preview executed a real bind")
	}
	p.advance(20 * time.Second)
	if s.busy || s.binding || s.taskCancel != nil || s.service != nil || s.engineState.State != "running" {
		t.Fatal("preview bind did not stay in memory", s.busy, s.engineState.State)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewScenesAllLoadAndSaveSettingsPreservesProxy(t *testing.T) {
	home := isolatePreviewHome(t)
	if len(previewScenes) == 0 || previewSceneZhLabel(previewScenes[0].labelKey) != "测评 · 环境未就绪" {
		t.Fatalf("previewScenes[0] must be 测评 · 环境未就绪, got %+v", previewScenes)
	}

	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1120, 2200)
	for i, scene := range previewScenes {
		p.loadScene(i)
		label := previewSceneZhLabel(scene.labelKey)
		if label != "模型库 · 卡片视图" && label != "模型库 · 下载进行中与失败" && label != "模型库 · PolyStrata 引导安装与网络提示" && label != "模型库 · PolyStrata 模型包下载" && len(p.state.downloads) != 0 {
			t.Fatalf("scene %q unexpectedly seeded %d downloads", label, len(p.state.downloads))
		}
		p.themeMode = 1
		tt.Frame()
		for _, retiredFold := range []string{"报告详情", "间隔详情", "任务详情", "原始字段", "运行原始详情", "查看准备详情", "测评条件"} {
			if tt.HasText(retiredFold) {
				t.Fatalf("scene %q still renders retired card fold %q", label, retiredFold)
			}
		}
		p.themeMode = 2
		tt.Frame()
	}

	p.loadScene(0)
	p.dispatch(previewSettings{patch: map[string]json.RawMessage{
		"download_proxy": json.RawMessage(`"http://127.0.0.1:7890"`),
	}})
	if got := emptyText(p.state.settings.Effective.DownloadProxy); got != "http://127.0.0.1:7890" {
		t.Fatalf("Effective.DownloadProxy = %q, want http://127.0.0.1:7890", got)
	}
	assertPreviewHomeClean(t, home)
}
