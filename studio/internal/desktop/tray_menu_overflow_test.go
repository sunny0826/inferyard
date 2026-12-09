package desktop

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"inferyard/studio/internal/l10n"
)

func assertValidUTF16AndGraphemes(t *testing.T, s string, maxUTF16 int) {
	t.Helper()
	if !utf8.ValidString(s) {
		t.Fatalf("invalid UTF-8 string: %q", s)
	}
	for _, r := range s {
		if utf16.IsSurrogate(r) {
			t.Fatalf("string contains lone surrogate rune %U: %q", r, s)
		}
	}
	encoded := utf16.Encode([]rune(s))
	if maxUTF16 > 0 && len(encoded) > maxUTF16 {
		t.Fatalf("UTF-16 code units = %d > %d for %q", len(encoded), maxUTF16, s)
	}
	if prefix, suffix, ok := strings.Cut(s, "…"); ok {
		if prefix != "" {
			last, _ := utf8.DecodeLastRuneInString(prefix)
			if last == 0x200D || unicode.IsSpace(last) {
				t.Fatalf("dangling trailing rune %U before ellipsis in %q", last, s)
			}
		}
		if suffix != "" {
			first, _ := utf8.DecodeRuneInString(suffix)
			if first == 0x200D || unicode.Is(unicode.Mn, first) || isTrayEmojiVariationOrTone(first) {
				t.Fatalf("orphaned extender rune %U after ellipsis in %q", first, s)
			}
		}
	}
}

func assertTrayBoundaryAlignment(t *testing.T, original, truncated string) {
	t.Helper()
	if truncated == original || truncated == "…" {
		return
	}
	prefix, suffix, ok := strings.Cut(truncated, "…")
	if !ok {
		t.Fatalf("expected ellipsis in %q (from %q)", truncated, original)
	}
	offsets := trayGraphemeOffsets(original)
	if prefix != "" && (!strings.HasPrefix(original, prefix) || !slices.Contains(offsets, len(prefix))) {
		t.Fatalf("prefix %q split grapheme boundary of %q", prefix, original)
	}
	if suffix != "" {
		start := len(original) - len(suffix)
		if !strings.HasSuffix(original, suffix) || !slices.Contains(offsets, start) {
			t.Fatalf("suffix %q split grapheme boundary of %q", suffix, original)
		}
	}
}

func TestTrayGraphemeOffsetsAndMiddleTruncationSafety(t *testing.T) {
	const (
		family    = "👨‍👩‍👧‍👦"
		skinTone  = "👍🏽"
		flagCN    = "🇨🇳"
		combining = "e\u0301"
		hangulNFD = "\u1112\u1161\u11ab" // decomposed 한
	)
	seq := family + skinTone + flagCN + combining + hangulNFD + "模"
	offsets := trayGraphemeOffsets(seq)
	var got []string
	for i := 1; i < len(offsets); i++ {
		got = append(got, seq[offsets[i-1]:offsets[i]])
	}
	want := []string{family, skinTone, flagCN, combining, hangulNFD, "模"}
	if !slices.Equal(got, want) {
		t.Fatalf("trayGraphemeOffsets clusters = %q, want %q", got, want)
	}
	hangulModel := strings.Repeat("a", 15) + hangulNFD + strings.Repeat("b", 24)
	hangulCut := trayMiddleTruncate(hangulModel, trayMenuMaxGraphemes)
	assertValidUTF16AndGraphemes(t, hangulCut, 0)
	assertTrayBoundaryAlignment(t, hangulModel, hangulCut)

	modelA := "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q4_K_M.gguf"
	modelB := "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q8_0.gguf"
	cutA := trayMiddleTruncate(modelA, trayMenuMaxGraphemes)
	cutB := trayMiddleTruncate(modelB, trayMenuMaxGraphemes)
	if len(trayGraphemeOffsets(cutA))-1 > trayMenuMaxGraphemes || len(trayGraphemeOffsets(cutB))-1 > trayMenuMaxGraphemes {
		t.Fatalf("trayMiddleTruncate exceeded %d graphemes: A=%q B=%q", trayMenuMaxGraphemes, cutA, cutB)
	}
	if cutA == cutB || !strings.HasSuffix(cutA, "-Q4_K_M.gguf") || !strings.HasSuffix(cutB, "-Q8_0.gguf") {
		t.Fatalf("middle truncation lost distinguishing suffixes: A=%q B=%q", cutA, cutB)
	}

	emojiModel := "🚀👨‍👩‍👧‍👦👍🏽模型测试-Qwen4-35B-Uncensored-AD-Q4_K_M.gguf"
	for _, maxG := range []int{6, 10, 18, 28} {
		out := trayMiddleTruncate(emojiModel, maxG)
		assertValidUTF16AndGraphemes(t, out, 0)
		assertTrayBoundaryAlignment(t, emojiModel, out)
		if gotG := len(trayGraphemeOffsets(out)) - 1; gotG > maxG {
			t.Fatalf("maxGraphemes=%d exceeded: got %d (%q)", maxG, gotG, out)
		}
	}
	for _, maxU16 := range []int{8, 16, 24, 36, 48} {
		out := trayMiddleTruncateUTF16(emojiModel, maxU16)
		assertValidUTF16AndGraphemes(t, out, maxU16)
		assertTrayBoundaryAlignment(t, emojiModel, out)
	}
}

func TestTrayTooltipRespectsWindowsUTF16Budget(t *testing.T) {
	emojiDense := strings.Repeat("🚀👨‍👩‍👧‍👦👍🏽模型e\u0301 ", 16)
	for _, budget := range []int{12, 27, 63, 123, trayTooltipMaxUTF16} {
		clamped := trayClampTooltipUTF16(emojiDense, budget)
		assertValidUTF16AndGraphemes(t, clamped, budget)
	}

	for _, lang := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(lang)

		singleLong := TrayEngineStatus{
			State:       TrayEngineRunning,
			ActiveCount: 1,
			Services: []TrayServiceSummary{{
				ModelName:  "🚀模型测试👨‍👩‍👧‍👦/gguf/Qwen4-35B-A3B-Uncensored-AD-Q4_K_M.gguf",
				EngineName: "llama.cpp",
				State:      TrayEngineRunning,
				Port:       18080,
			}},
		}
		singleTip := trayToolTip(singleLong)
		assertValidUTF16AndGraphemes(t, singleTip, trayTooltipMaxUTF16)
		if !strings.Contains(singleTip, "Q4_K_M.gguf") || !strings.Contains(singleTip, ":18080") {
			t.Fatalf("lang=%s single tooltip lost model suffix or port: %q", lang, singleTip)
		}

		crowded := TrayEngineStatus{
			State:       TrayEngineRunning,
			ActiveCount: 3,
			ExitedCount: 2,
			Services: []TrayServiceSummary{
				{ModelName: "模型A-🚀👨‍👩‍👧‍👦-Qwen4-35B-Q4_K_M.gguf", EngineName: "llama.cpp", State: TrayEngineRunning, Port: 8080},
				{ModelName: "模型B-👍🏽-Qwen4-35B-Q8_0.gguf", EngineName: "mlx-lm", State: TrayEngineRunning, Port: 8081},
				{ModelName: "模型C-🇨🇳-DeepSeek-R1-Distill-Q4_K_M.gguf", EngineName: "vllm", State: TrayEngineRunning, Port: 8082},
			},
			Benchmarks: TrayBenchmarkSummary{RunningCount: 2, QueuedCount: 5},
			Downloads:  TrayDownloadSummary{ActiveCount: 2, ProgressPct: 75},
			Tunnels: []TrayTunnelSummary{
				{NodeName: "超长远端推理节点🚀👨‍👩‍👧‍👦-Cluster-01", ModelName: "recompute-20261205/gguf/Qwen4-35B-Uncensored-AD-Q4_K_M.gguf", LocalURL: "http://127.0.0.1:18001/v1"},
				{NodeName: "超长远端推理节点👍🏽-Cluster-02", ModelName: "recompute-20261205/gguf/Qwen4-35B-Uncensored-AD-Q8_0.gguf", LocalURL: "http://127.0.0.1:18002/v1"},
			},
		}
		crowdedTip := trayToolTip(crowded)
		assertValidUTF16AndGraphemes(t, crowdedTip, trayTooltipMaxUTF16)
		if strings.HasSuffix(crowdedTip, "\n…") {
			t.Fatalf("lang=%s crowded tooltip left trailing newline before ellipsis: %q", lang, crowdedTip)
		}

		singleCrowded := singleLong
		singleCrowded.ExitedCount = 1
		singleCrowded.Benchmarks = crowded.Benchmarks
		singleCrowded.Downloads = crowded.Downloads
		singleCrowded.Tunnels = crowded.Tunnels
		assertValidUTF16AndGraphemes(t, trayToolTip(singleCrowded), trayTooltipMaxUTF16)
		restore()
	}
}

func TestBuildTrayMenuBoundsLongModelNamesAndEngineLabels(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageEn)
	defer restore()

	const (
		longQ4 = "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q4_K_M.gguf"
		longQ8 = "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q8_0.gguf"
		longDL = "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-IQ4_XS.gguf"
	)

	items := buildTrayMenu(TrayEngineStatus{
		State:       TrayEngineRunning,
		ActiveCount: 2,
		Services: []TrayServiceSummary{
			{ModelName: longQ4, EngineName: "llama.cpp", State: TrayEngineRunning, Port: 8080, OnViewService: func() {}},
			{ModelName: longQ8, EngineName: "mlx-lm", State: TrayEngineRunning, Port: 8081, OnViewService: func() {}},
		},
		Downloads: TrayDownloadSummary{
			ActiveCount:   1,
			ProgressPct:   45,
			PrimaryName:   longDL,
			OnOpenLibrary: func() {},
		},
		Tunnels: []TrayTunnelSummary{{
			TunnelID:  "tun-1",
			NodeName:  "mac-studio-ultra-cluster-node-01",
			ModelName: longQ4,
			LocalURL:  "http://127.0.0.1:18080/v1",
			OnCopy:    func() {},
		}},
	}, nil, nil).Items()

	svc1, svc2 := items[0], items[1]
	assertValidUTF16AndGraphemes(t, svc1.Label, 0)
	assertValidUTF16AndGraphemes(t, svc2.Label, 0)
	if len(trayGraphemeOffsets(svc1.Label))-1 > trayMenuMaxGraphemes || len(trayGraphemeOffsets(svc2.Label))-1 > trayMenuMaxGraphemes {
		t.Fatalf("service menu labels exceeded %d graphemes: %q / %q", trayMenuMaxGraphemes, svc1.Label, svc2.Label)
	}
	if svc1.Label == svc2.Label || !strings.HasSuffix(svc1.Label, "Q4_K_M.gguf") || !strings.HasSuffix(svc2.Label, "Q8_0.gguf") {
		t.Fatalf("service menu labels not distinguishable: %q vs %q", svc1.Label, svc2.Label)
	}
	if !strings.Contains(svc1.Subtitle, "llama.cpp") || !strings.Contains(svc2.Subtitle, "mlx-lm") || svc1.Badge != ":8080" || svc2.Badge != ":8081" {
		t.Fatalf("engine subtitle or port badge lost: svc1=(%q,%q) svc2=(%q,%q)", svc1.Subtitle, svc1.Badge, svc2.Subtitle, svc2.Badge)
	}

	dlItem := items[3]
	if len(trayGraphemeOffsets(dlItem.Subtitle))-1 > trayMenuMaxGraphemes || !strings.HasSuffix(dlItem.Subtitle, "IQ4_XS.gguf") {
		t.Fatalf("download subtitle not bounded or lost suffix: %q", dlItem.Subtitle)
	}

	tunItem := items[5]
	assertValidUTF16AndGraphemes(t, tunItem.Label, 0)
	if !strings.Contains(tunItem.Label, "Q4_K_M.gguf") || !strings.Contains(tunItem.Label, "node-01") {
		t.Fatalf("tunnel label lost distinguishing model/node suffix: %q", tunItem.Label)
	}
}
