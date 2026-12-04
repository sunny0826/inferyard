// Package remixicon provides embedded Remix Icon (https://remixicon.com) line icons for Studio.
// Upstream icons are licensed under Remix Icon License v1.0 (https://github.com/Remix-Design/RemixIcon/blob/v4.9.1/License).
package remixicon

import (
	"embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed svg/*.svg
var svgFS embed.FS

var (
	cacheMu sync.Mutex
	cache   = map[string]*ui.SVG{}
)

func load(name string) *ui.SVG {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if svg, ok := cache[name]; ok {
		return svg
	}
	data, err := svgFS.ReadFile("svg/" + name + ".svg")
	if err != nil {
		panic("remixicon: missing embedded svg " + name + ": " + err.Error())
	}
	svg := ui.MustParseSVG(data)
	cache[name] = svg
	return svg
}

func Activity() *ui.SVG          { return load("pulse-line") }
func ArrowLeft() *ui.SVG         { return load("arrow-left-line") }
func ArrowRight() *ui.SVG        { return load("arrow-right-line") }
func ArrowUp() *ui.SVG           { return load("arrow-up-line") }
func ArrowUpRight() *ui.SVG      { return load("arrow-right-up-line") }
func Bell() *ui.SVG              { return load("notification-3-line") }
func Box() *ui.SVG               { return load("box-3-line") }
func Check() *ui.SVG             { return load("check-line") }
func ChevronDown() *ui.SVG       { return load("arrow-down-s-line") }
func ChevronRight() *ui.SVG      { return load("arrow-right-s-line") }
func ChevronUp() *ui.SVG         { return load("arrow-up-s-line") }
func CircleAlert() *ui.SVG       { return load("error-warning-line") }
func CircleArrowUp() *ui.SVG     { return load("arrow-up-circle-line") }
func CircleCheck() *ui.SVG       { return load("checkbox-circle-line") }
func Clock() *ui.SVG             { return load("time-line") }
func Code() *ui.SVG              { return load("code-s-slash-line") }
func Copy() *ui.SVG              { return load("file-copy-line") }
func Cpu() *ui.SVG               { return load("cpu-line") }
func Download() *ui.SVG          { return load("download-2-line") }
func ExternalLink() *ui.SVG      { return load("external-link-line") }
func Eye() *ui.SVG               { return load("eye-line") }
func FileSearch() *ui.SVG        { return load("search-line") }
func FileText() *ui.SVG          { return load("file-text-line") }
func Folder() *ui.SVG            { return load("folder-3-line") }
func FolderOpen() *ui.SVG        { return load("folder-open-line") }
func FolderPlus() *ui.SVG        { return load("folder-add-line") }
func Gauge() *ui.SVG             { return load("speed-up-line") }
func Globe() *ui.SVG             { return load("global-line") }
func HardDrive() *ui.SVG         { return load("hard-drive-2-line") }
func History() *ui.SVG           { return load("history-line") }
func Inbox() *ui.SVG             { return load("inbox-2-line") }
func Info() *ui.SVG              { return load("information-line") }
func Layers() *ui.SVG            { return load("stack-line") }
func Link() *ui.SVG              { return load("link") }
func List() *ui.SVG              { return load("list-unordered") }
func Monitor() *ui.SVG           { return load("computer-line") }
func Moon() *ui.SVG              { return load("moon-line") }
func PanelBottomClose() *ui.SVG  { return load("layout-bottom-line") }
func Play() *ui.SVG              { return load("play-line") }
func Plus() *ui.SVG              { return load("add-line") }
func RefreshCw() *ui.SVG         { return load("refresh-line") }
func RotateCw() *ui.SVG          { return load("restart-line") }
func Search() *ui.SVG            { return load("search-line") }
func Server() *ui.SVG            { return load("server-line") }
func Settings() *ui.SVG          { return load("settings-3-line") }
func Share() *ui.SVG             { return load("upload-2-line") }
func SlidersHorizontal() *ui.SVG { return load("equalizer-2-line") }
func Square() *ui.SVG            { return load("stop-line") }
func Star() *ui.SVG              { return load("star-line") }
func Sun() *ui.SVG               { return load("sun-line") }
func Trash() *ui.SVG             { return load("delete-bin-line") }
func TriangleAlert() *ui.SVG     { return load("alert-line") }
func Unlink() *ui.SVG            { return load("link-unlink") }
func X() *ui.SVG                 { return load("close-line") }
