package pages

import (
	"embed"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

//go:embed brand_icons/*.svg
var brandIconsFS embed.FS

func mustBrandSVG(file string) *ui.SVG {
	b, err := brandIconsFS.ReadFile("brand_icons/" + file)
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(b)
}

var (
	svgBrandLlamaCpp    = mustBrandSVG("llamacpp.svg")
	svgBrandPolyStrata  = mustBrandSVG("polystrata-color.svg")
	svgBrandStrataLight = mustBrandSVG("strata-light.svg")
	svgBrandStrataDark  = mustBrandSVG("strata-dark.svg")
	svgBrandMLX         = mustBrandSVG("mlx.svg")
	svgBrandVLLM        = mustBrandSVG("vllm-color.svg")
	svgBrandOllama      = mustBrandSVG("ollama.svg")
	svgBrandLMStudio    = mustBrandSVG("lmstudio.svg")

	svgBrandQwen        = mustBrandSVG("qwen-color.svg")
	svgBrandGemma       = mustBrandSVG("gemma-color.svg")
	svgBrandMeta        = mustBrandSVG("meta-color.svg")
	svgBrandDeepSeek    = mustBrandSVG("deepseek-color.svg")
	svgBrandHuggingFace = mustBrandSVG("huggingface-color.svg")
	svgBrandZai         = mustBrandSVG("zai.svg")
	svgBrandLiquid      = mustBrandSVG("liquid.svg")
	svgBrandMistral     = mustBrandSVG("mistral-color.svg")
	svgBrandOpenAI      = mustBrandSVG("openai.svg")
	svgBrandMicrosoft   = mustBrandSVG("microsoft-color.svg")
	svgBrandKimi        = mustBrandSVG("kimi-color.svg")
	svgBrandMiniMax     = mustBrandSVG("minimax-color.svg")
	svgBrandHunyuan     = mustBrandSVG("hunyuan-color.svg")
	svgBrandNvidia      = mustBrandSVG("nvidia-color.svg")
	svgBrandYi          = mustBrandSVG("yi-color.svg")
	svgBrandOpenBMB     = mustBrandSVG("openbmb-color.svg")
	svgBrandInternLM    = mustBrandSVG("internlm-color.svg")
	svgBrandCohere      = mustBrandSVG("cohere-color.svg")
	svgBrandDoubao      = mustBrandSVG("doubao-color.svg")
	svgBrandBaidu       = mustBrandSVG("baidu-color.svg")
	svgBrandStepFun     = mustBrandSVG("stepfun-color.svg")
	svgBrandBaichuan    = mustBrandSVG("baichuan-color.svg")
	svgBrandIBM         = mustBrandSVG("ibm.svg")
	svgBrandTII         = mustBrandSVG("tii-color.svg")
	svgBrandXiaomiMiMo  = mustBrandSVG("xiaomimimo.svg")
	svgBrandLing        = mustBrandSVG("ling-color.svg")
	svgBrandLongCat     = mustBrandSVG("longcat-color.svg")
	svgBrandModelScope  = mustBrandSVG("modelscope-color.svg")

	svgBrandApple   = mustBrandSVG("apple.svg")
	svgBrandWindows = mustBrandSVG("windows-color.svg")
	svgBrandLinux   = mustBrandSVG("linux.svg")
	svgBrandAMD     = mustBrandSVG("amd.svg")
	svgBrandIntel   = mustBrandSVG("intel-color.svg")
	svgBrandVulkan  = mustBrandSVG("vulkan-color.svg")
)

type brandIconRule struct {
	svg        *ui.SVG
	monochrome bool
	subs       []string
	tokens     []string
}

func isBrandTokenRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

func hasBrandToken(lower, token string) bool {
	if token == "" {
		return false
	}
	for offset := 0; ; {
		idx := strings.Index(lower[offset:], token)
		if idx < 0 {
			return false
		}
		start, end := offset+idx, offset+idx+len(token)
		if (start == 0 || !isBrandTokenRune(rune(lower[start-1]))) &&
			(end == len(lower) || !isBrandTokenRune(rune(lower[end]))) {
			return true
		}
		offset = start + 1
	}
}

func hasAnySubstring(lower string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func matchBrandRules(lower string, rules []brandIconRule) (*ui.SVG, bool, bool) {
	for _, r := range rules {
		if hasAnySubstring(lower, r.subs...) {
			return r.svg, r.monochrome, true
		}
		for _, tok := range r.tokens {
			if hasBrandToken(lower, tok) {
				return r.svg, r.monochrome, true
			}
		}
	}
	return nil, false, false
}

var brandModelIconRules = []brandIconRule{
	{svg: svgBrandDeepSeek, subs: []string{"deepseek", "janus", "dsv3", "dsv4"}},
	{svg: svgBrandNvidia, subs: []string{"nemotron", "nvidia"}},
	{svg: svgBrandOpenBMB, subs: []string{"minicpm", "openbmb"}},
	{svg: svgBrandLiquid, monochrome: true, subs: []string{"lfm", "liquid"}},
	{svg: svgBrandZai, monochrome: true, subs: []string{"glm", "chatglm", "zhipu", "codegeex", "cogvlm"}, tokens: []string{"zai"}},
	{svg: svgBrandHunyuan, subs: []string{"hunyuan", "hy4-flash"}, tokens: []string{"hy4"}},
	{svg: svgBrandKimi, subs: []string{"kimi", "moonshot", "moonlight"}},
	{svg: svgBrandMiniMax, subs: []string{"minimax"}},
	{svg: svgBrandMistral, subs: []string{"mistral", "mixtral", "ministral", "codestral", "devstral", "pixtral", "mathstral", "magistral"}},
	{svg: svgBrandGemma, subs: []string{"gemma"}},
	{svg: svgBrandOpenAI, monochrome: true, subs: []string{"gpt-oss", "openai", "gpt-4", "gpt-3", "gpt4"}, tokens: []string{"gpt"}},
	{svg: svgBrandMicrosoft, subs: []string{"phi-", "phi2", "phi3", "phi4", "bitnet", "wizardlm", "orca-2", "microsoft"}, tokens: []string{"phi"}},
	{svg: svgBrandInternLM, subs: []string{"internlm", "internvl"}},
	{svg: svgBrandCohere, subs: []string{"command-r", "command_r", "c4ai", "aya-", "aya_", "cohere"}, tokens: []string{"aya"}},
	{svg: svgBrandDoubao, subs: []string{"doubao", "seed-oss", "seed-coder", "bytedance", "ui-tars"}},
	{svg: svgBrandBaidu, subs: []string{"ernie", "paddleocr", "baidu"}},
	{svg: svgBrandStepFun, subs: []string{"stepfun", "step-1", "step-2", "step-3", "step1", "step2", "step3", "step-audio"}},
	{svg: svgBrandBaichuan, subs: []string{"baichuan"}},
	{svg: svgBrandIBM, monochrome: true, subs: []string{"granite"}, tokens: []string{"ibm"}},
	{svg: svgBrandTII, subs: []string{"falcon", "tiiuae"}},
	{svg: svgBrandXiaomiMiMo, monochrome: true, subs: []string{"mimo", "xiaomi"}},
	{svg: svgBrandLongCat, subs: []string{"longcat", "meituan"}},
	{svg: svgBrandLing, subs: []string{"bailing", "inclusionai", "ling-", "ring-"}, tokens: []string{"ling"}},
	{svg: svgBrandYi, subs: []string{"01-ai"}, tokens: []string{"yi"}},
	{svg: svgBrandQwen, subs: []string{"qwen", "qwq", "tongyi", "marco-o1"}},
	{svg: svgBrandHuggingFace, subs: []string{"smollm", "smolvlm", "starcoder", "zephyr", "huggingface"}},
}

var brandOSIconRules = []brandIconRule{
	{svg: svgBrandApple, monochrome: true, subs: []string{"darwin", "macos", "mac os", "osx", "apple"}},
	{svg: svgBrandWindows, subs: []string{"windows", "win32", "win64"}, tokens: []string{"win"}},
	{svg: svgBrandLinux, monochrome: true, subs: []string{"linux", "ubuntu", "debian", "arch", "fedora", "centos", "rhel", "alpine", "nixos", "omarchy", "manjaro", "suse"}},
}

var brandHardwareIconRules = []brandIconRule{
	{svg: svgBrandNvidia, subs: []string{"nvidia", "geforce", "rtx", "gtx", "quadro", "tesla", "cuda", "hopper", "ada lovelace", "blackwell", "ampere", "turing", "gb10", "h100", "h200", "a100", "l40"}},
	{svg: svgBrandApple, monochrome: true, subs: []string{"apple", "metal", "darwin", "macos", "m1 ", "m2 ", "m3 ", "m4 ", "m5 "}, tokens: []string{"m1", "m2", "m3", "m4", "m5"}},
	{svg: svgBrandAMD, monochrome: true, subs: []string{"amd", "radeon", "ryzen", "epyc", "threadripper", "instinct", "rocm", "rdna", "cdna"}, tokens: []string{"hip"}},
	{svg: svgBrandIntel, subs: []string{"intel", "xeon", "pentium", "celeron", "sycl", "oneapi", "iris", "uhd graphics", "core(tm)", "core ultra"}, tokens: []string{"arc", "core"}},
	{svg: svgBrandVulkan, subs: []string{"vulkan"}},
}

var brandBackendIcons = map[string]struct {
	svg        *ui.SVG
	monochrome bool
}{
	"cuda":   {svgBrandNvidia, false},
	"metal":  {svgBrandApple, true},
	"hip":    {svgBrandAMD, true},
	"sycl":   {svgBrandIntel, false},
	"vulkan": {svgBrandVulkan, false},
}

func resolveBrandModelIcon(modelName string) (*ui.SVG, bool) {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if svg, mono, ok := matchBrandRules(lower, brandModelIconRules); ok {
		return svg, mono
	}
	if hasAnySubstring(strings.ReplaceAll(lower, "ollama", ""), "llama", "codellama", "vicuna") {
		return svgBrandMeta, false
	}
	return svgBrandHuggingFace, false
}

func renderBrandModelIcon(c *ui.Context, modelName string, size float32) {
	t := tokens(c)
	svg, monochrome := resolveBrandModelIcon(modelName)
	if monochrome {
		ui.Icon(c, svg).Size(size, size).TextColor(t.Color.FgPrimary)
		return
	}
	ui.Image(c, svg).Size(size, size).TextColor(t.Color.FgPrimary)
}

func resolveBrandEngineIcon(engineName string, dark bool) (*ui.SVG, bool) {
	lower := strings.ToLower(strings.TrimSpace(engineName))
	switch {
	case strings.Contains(lower, "polystrata"):
		return svgBrandPolyStrata, true
	case strings.Contains(lower, "strata"):
		if dark {
			return svgBrandStrataDark, true
		}
		return svgBrandStrataLight, true
	case strings.Contains(lower, "vllm"):
		return svgBrandVLLM, true
	case hasAnySubstring(lower, "lm studio", "lmstudio") || hasBrandToken(lower, "lms"):
		return svgBrandLMStudio, false
	case strings.Contains(lower, "ollama"):
		return svgBrandOllama, false
	case strings.Contains(lower, "mlx"):
		return svgBrandMLX, false
	case strings.Contains(lower, "llama"):
		return svgBrandLlamaCpp, false
	default:
		return nil, false
	}
}

func renderBrandEngineIcon(c *ui.Context, engineName string, size float32, tint ui.Color) {
	svg, colorImage := resolveBrandEngineIcon(engineName, c.Theme().Dark)
	switch {
	case svg == nil:
		components.Icon(c, remixicon.Server).Size(size, size).TextColor(tint)
	case colorImage:
		ui.Image(c, svg).Size(size, size).TextColor(tint)
	default:
		ui.Icon(c, svg).Size(size, size).TextColor(tint)
	}
}

func renderBrandIconWithFallback(c *ui.Context, svg *ui.SVG, monochrome bool, size float32, fallback func() *ui.SVG, tint ui.Color) {
	switch {
	case svg == nil:
		components.Icon(c, fallback).Size(size, size).Shrink(0).TextColor(tint)
	case monochrome:
		ui.Icon(c, svg).Size(size, size).Shrink(0).TextColor(tint)
	default:
		ui.Image(c, svg).Size(size, size).Shrink(0)
	}
}

func resolveBrandOSIcon(osHint string) (*ui.SVG, bool) {
	svg, mono, _ := matchBrandRules(strings.ToLower(strings.TrimSpace(osHint)), brandOSIconRules)
	return svg, mono
}

func renderBrandOSIcon(c *ui.Context, osHint string, size float32, tint ui.Color) {
	svg, mono := resolveBrandOSIcon(osHint)
	renderBrandIconWithFallback(c, svg, mono, size, remixicon.Monitor, tint)
}

func resolveBrandHardwareIcon(hwHint string) (*ui.SVG, bool) {
	svg, mono, _ := matchBrandRules(strings.ToLower(strings.TrimSpace(hwHint)), brandHardwareIconRules)
	return svg, mono
}

func renderBrandHardwareIcon(c *ui.Context, hwHint string, size float32, fallback func() *ui.SVG, tint ui.Color) {
	svg, mono := resolveBrandHardwareIcon(hwHint)
	renderBrandIconWithFallback(c, svg, mono, size, fallback, tint)
}

func resolveBrandBackendIcon(backend string) (*ui.SVG, bool) {
	entry := brandBackendIcons[core.NormalizeComputeBackend(backend)]
	return entry.svg, entry.monochrome
}

func renderBrandBackendIcon(c *ui.Context, backend string, size float32, tint ui.Color) bool {
	svg, mono := resolveBrandBackendIcon(backend)
	if svg == nil {
		return false
	}
	if mono {
		ui.Icon(c, svg).Size(size, size).Shrink(0).TextColor(tint)
		return true
	}
	ui.Image(c, svg).Size(size, size).Shrink(0)
	return true
}

func hardwarePrimaryBrandHint(hw deviceObject) string {
	if hw == nil {
		return ""
	}
	if hw.flag("apple_silicon") {
		return "apple"
	}
	if gpu := hw.object("gpu"); gpu != nil {
		for _, item := range gpu.list("devices") {
			if name := strings.TrimSpace(deviceItem(item).valueWithMissing("name", "")); name != "" {
				if svg, _ := resolveBrandHardwareIcon(name); svg != nil {
					return name
				}
			}
		}
	}
	if cpu := strings.TrimSpace(hw.valueWithMissing("cpu_model", "")); cpu != "" {
		return cpu
	}
	return strings.TrimSpace(hw.valueWithMissing("architecture", ""))
}

func nodeOSHint(node core.NodeSnapshot) string {
	if hint := strings.TrimSpace(node.Record.OS + " " + node.Record.Platform); hint != "" {
		return hint
	}
	if node.Record.NodeID == "" || node.Record.NodeID == core.LocalNodeID {
		return runtime.GOOS
	}
	return ""
}

func nodeGPUHint(node core.NodeSnapshot, hwLabel string) string {
	if len(node.DeviceSnapshot.Snapshot) > 0 {
		if snap, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); err == nil {
			if hint := hardwarePrimaryBrandHint(snap.object("hardware")); hint != "" {
				return hint
			}
		}
	}
	if s := strings.TrimSpace(node.Record.HardwareSummary); s != "" {
		if svg, _ := resolveBrandHardwareIcon(s); svg != nil {
			return s
		}
	}
	return strings.TrimSpace(hwLabel)
}

func distinctNodeGPUHint(node core.NodeSnapshot, hwLabel string) string {
	gpuHint := nodeGPUHint(node, hwLabel)
	gpuSVG, _ := resolveBrandHardwareIcon(gpuHint)
	if gpuSVG == nil {
		return ""
	}
	if osSVG, _ := resolveBrandOSIcon(nodeOSHint(node)); osSVG != nil && gpuSVG == osSVG {
		return ""
	}
	return gpuHint
}

func renderModelSourceLogo(c *ui.Context, rawURL, sourceLabel string, size float32, fallbackTint ui.Color) {
	hint := strings.ToLower(strings.TrimSpace(rawURL + " " + sourceLabel))
	switch {
	case strings.Contains(hint, "huggingface"):
		ui.Image(c, svgBrandHuggingFace).Size(size, size).Shrink(0)
	case strings.Contains(hint, "modelscope"):
		ui.Image(c, svgBrandModelScope).Size(size, size).Shrink(0)
	default:
		components.Icon(c, remixicon.Globe).Size(size, size).Shrink(0).TextColor(fallbackTint)
	}
}

func brandIconTileBg(c *ui.Context) ui.Color {
	t := tokens(c)
	if c.Theme().Dark {
		return t.Color.Elevated
	}
	return t.Color.Sunken
}

func brandIconBox(c *ui.Context, size, radius float32, render func()) {
	t := tokens(c)
	if radius <= 0 {
		radius = t.Radius.SM
	}
	ui.Box(c).Size(size, size).Radius(radius).Shrink(0).AlignSelf(ui.Center).
		Background(brandIconTileBg(c)).Border(1, t.Color.BorderSubtle).
		AlignItems(ui.Center).Justify(ui.Center).Children(render)
}

func modelIconBox(c *ui.Context, modelName string, size, radius float32) {
	brandIconBox(c, size, radius, func() { renderBrandModelIcon(c, modelName, size*0.64) })
}

func engineIconKind(name string) stateKind {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case hasAnySubstring(lower, "polystrata", "strata"):
		return stateSuccess
	case strings.Contains(lower, "mlx"):
		return stateActive
	case strings.Contains(lower, "llama"):
		return stateInfo
	default:
		return stateNeutral
	}
}

func engineIconBox(c *ui.Context, name string, size, radius float32) {
	brandIconBox(c, size, radius, func() { renderBrandEngineIcon(c, name, size*0.62, tokens(c).Color.FgPrimary) })
}

func enginePillWithHint(c *ui.Context, label, hint string) {
	t := tokens(c)
	if strings.TrimSpace(hint) == "" {
		hint = label
	}
	scale := stateScale(c, engineIconKind(hint))
	pill := ui.Row(c).Shrink(0).AlignSelf(ui.Center).AlignItems(ui.Center).MinHeight(22).Gap(t.Density.Tight).
		Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Full).Background(scale.SubtleBg)
	if c.Preferences().HighContrast {
		pill.Border(1, scale.Border)
	}
	pill.Children(func() {
		renderBrandEngineIcon(c, hint, 12, scale.Fg)
		ui.Text(c, label).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
	})
}

func (s *viewState) modelIconHint(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	base := displayName(trimmed)
	for _, m := range s.activeRegistry().Models {
		if m.Name == trimmed || modelLabel(m) == trimmed || (base != "" && m.Name == base) {
			return trimmed + " " + m.Name + " " + displayName(m.Path) + " " + m.Architecture
		}
	}
	return trimmed
}

func (s *viewState) engineIconHint(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	for _, e := range s.activeRegistry().Engines {
		if e.Name == trimmed {
			return engineFamilyTitle(e.Family, e.Name) + " " + e.Family + " " + trimmed
		}
	}
	return trimmed
}

func (s *viewState) enginePill(c *ui.Context, name string) {
	enginePillWithHint(c, name, s.engineIconHint(name))
}

func inlineBadge(c *ui.Context, label string, kind stateKind, opts badgeOptions) ui.Element {
	return badge(c, label, kind, opts).AlignSelf(ui.Center)
}

func inlineButton(c *ui.Context, variant components.ButtonVariant, label string) ui.Element {
	return sizedButton(c, variant, sizeSM, label).AlignSelf(ui.Center)
}

func chevronBox(c *ui.Context, expanded bool) {
	t := tokens(c)
	chev := remixicon.ChevronRight
	if expanded {
		chev = remixicon.ChevronDown
	}
	ui.Box(c).Size(20, 20).Shrink(0).AlignSelf(ui.Center).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		components.Icon(c, chev).Size(14, 14).TextColor(t.Color.FgSecondary)
	})
}

func sidebarIconSlot(c *ui.Context, fn func()) {
	ui.Box(c).Size(16, 16).Shrink(0).AlignSelf(ui.Center).
		AlignItems(ui.Center).Justify(ui.Center).Children(fn)
}

func compactCard(c *ui.Context, el ui.Element, pad float32) (ui.Element, float32) {
	t := tokens(c)
	outer := t.Radius.LG
	return applyMaterial(c, el.Padding(pad), materialCard).Radius(outer), concentricRadius(outer, pad)
}
