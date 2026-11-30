package core

import (
	"slices"
	"strings"
	"testing"
)

func TestParseRunParamsRoundTripKeepsEveryFlag(t *testing.T) {
	layers, threads := 24, 8
	cases := []struct {
		family, in, want string
	}{
		{"llama-cpp", "-fa on -ctk q8_0 -ctv q8_0 -np 4", "-fa on -ctk q8_0 -ctv q8_0 -np 4"},
		{"llama-cpp", "-ctk f16 -ctv f16", "-ctk f16 -ctv f16"},
		{"llama-cpp", "-fa off --foo bar", "-fa off --foo bar"},
		{"llama-cpp", "--flash-attn=auto", "-fa auto"},
		{"llama-cpp", "-ctk q8_0 -ctv q4_0", "-ctk q8_0 -ctv q4_0"},
		{"llama-cpp", "-ctk q8_0", "-ctk q8_0"},
		{"vllm", "--gpu-memory-utilization 0.7 --kv-cache-dtype fp8_e5m2 -tp 2", "--gpu-memory-utilization 0.7 --tensor-parallel-size 2 --kv-cache-dtype fp8_e5m2"},
		{"mlx-lm", "--max-tokens 1000 --x", "--max-tokens 1000 --x"},
	}
	for _, c := range cases {
		req := StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 16384, GPULayers: &layers, Threads: &threads, ExtraArgs: strings.Fields(c.in)}
		p := ParseRunParams(c.family, req)
		out := p.Apply(c.family, req)
		if got := strings.Join(out.ExtraArgs, " "); got != c.want {
			t.Errorf("%s %q: got %q want %q", c.family, c.in, got, c.want)
		}
		if out.ContextSize != 16384 || *out.GPULayers != 24 || *out.Threads != 8 || out.Model != "m" {
			t.Errorf("%s %q: lost primary fields %+v", c.family, c.in, out)
		}
		again := ParseRunParams(c.family, out)
		if !slices.Equal(again.ComposeExtraArgs(c.family), out.ExtraArgs) {
			t.Errorf("%s %q: second round trip drifted", c.family, c.in)
		}
	}
}

func TestParseDrawerRunParamsLiftsOnlyDrawerValues(t *testing.T) {
	p := ParseDrawerRunParams("llama-cpp", StandaloneStartRequest{ExtraArgs: strings.Fields("-fa auto -ctk q8_0 -ctv q8_0 -np 3")})
	if p.FlashAttn != "" || p.KVCacheType != "q8_0" || p.ParallelSlots != "" {
		t.Fatalf("unexpected lift %+v", p)
	}
	if got := strings.Join(p.ExtraArgs, " "); got != "-fa auto -np 3" {
		t.Fatalf("remaining %q", got)
	}
	v := ParseDrawerRunParams("vllm", StandaloneStartRequest{ExtraArgs: strings.Fields("--gpu-memory-utilization 0.7 --max-num-seqs 64")})
	if v.GPUMemoryUtil != "" || v.MaxNumSeqs != "64" || strings.Join(v.ExtraArgs, " ") != "--gpu-memory-utilization 0.7" {
		t.Fatalf("vllm lift %+v", v)
	}
}

func TestRunParamsTiers(t *testing.T) {
	for _, family := range []string{"llama-cpp", "vllm", "mlx-lm"} {
		for _, tier := range []string{RunParamsTierBalanced, RunParamsTierMemory, RunParamsTierThroughput} {
			p := RunParams{ContextSize: 8192, TensorParallel: "2"}.WithTier(family, tier)
			if p.ContextSize != 8192 {
				t.Fatalf("%s/%s context changed", family, tier)
			}
			want := tier
			if family == "vllm" && tier != RunParamsTierBalanced {
				want = RunParamsTierCustom
			}
			if got := InferRunParamsTier(family, p); got != want {
				t.Errorf("%s/%s inferred %s want %s", family, tier, got, want)
			}
		}
	}
	if got := InferRunParamsTier("llama-cpp", RunParams{KVCacheType: "f16"}); got != RunParamsTierBalanced {
		t.Errorf("explicit f16 inferred %s", got)
	}
	if got := InferRunParamsTier("polystrata", RunParams{}); got != RunParamsTierBalanced {
		t.Errorf("polystrata inferred %s", got)
	}
	if got := InferRunParamsTier("llama-cpp", RunParams{ExtraArgs: []string{"--x"}}); got != RunParamsTierCustom {
		t.Errorf("extra args inferred %s", got)
	}
	if RunParamsTierMinContext(RunParamsTierMemory) != 32768 || RunParamsTierMinContext(RunParamsTierThroughput) != 16384 || RunParamsTierMinContext(RunParamsTierBalanced) != 0 {
		t.Error("tier context floors")
	}
}

func TestRunParamsKeepsExplicitOneAndEmptyValues(t *testing.T) {
	cases := []struct{ family, in string }{
		{"llama-cpp", "-np 1"},
		{"vllm", "--tensor-parallel-size 1"},
		{"vllm", "--max-num-seqs="},
		{"llama-cpp", "-ctk= -ctv="},
	}
	for _, c := range cases {
		req := StandaloneStartRequest{ContextSize: 4096, ExtraArgs: strings.Fields(c.in)}
		if got := strings.Join(ParseRunParams(c.family, req).Apply(c.family, req).ExtraArgs, " "); got != c.in {
			t.Errorf("%s %q round trip gave %q", c.family, c.in, got)
		}
	}
}

func TestRunParamsFieldsOverrideLeftoverFlags(t *testing.T) {
	base := StandaloneStartRequest{ContextSize: 4096, ExtraArgs: strings.Fields("-ctk f16 -ngl 20 --threads=6 -fa auto --keep 1")}
	p := ParseRunParams("llama-cpp", base)
	if p.GPULayers == nil || *p.GPULayers != 20 || p.Threads == nil || *p.Threads != 6 || p.FlashAttn != "auto" {
		t.Fatalf("lift %+v", p)
	}
	zero := 0
	p = p.WithTier("llama-cpp", RunParamsTierMemory)
	p.GPULayers = &zero
	out := p.Apply("llama-cpp", base)
	if got := strings.Join(out.ExtraArgs, " "); got != "-fa on -ctk q8_0 -ctv q8_0 --keep 1" {
		t.Fatalf("extra %q", got)
	}
	if *out.GPULayers != 0 || *out.Threads != 6 {
		t.Fatalf("primary %+v", out)
	}
	merged := applyStandaloneArgs(Startup{Family: "llama-cpp", Args: []string{"-m", "x.gguf"}}, out).Args
	if got := strings.Join(merged, " "); got != "-m x.gguf --n-gpu-layers 0 --threads 6 -fa on -ctk q8_0 -ctv q8_0 --keep 1" {
		t.Fatalf("launch args %q", got)
	}
}

func TestParseRunParamsUsesLastOccurrencePerFlagGroup(t *testing.T) {
	layers := 32
	cases := []struct {
		family, in string
		gpu        *int
	}{
		{"llama-cpp", "-fa on -fa off", nil},
		{"llama-cpp", "-fa", nil},
		{"llama-cpp", "-fa -fa off", nil},
		{"llama-cpp", "-fa off -fa", nil},
		{"llama-cpp", "-fa on --flash-attn=", nil},
		{"llama-cpp", "-ctk q8_0 -ctv q8_0 -ctk", nil},
		{"llama-cpp", "-np --foo -np 4", nil},
		{"llama-cpp", "-ngl=", &layers},
		{"llama-cpp", "-ngl 20 --n-gpu-layers=", nil},
		{"vllm", "--max-num-seqs 64 --max-num-seqs=", nil},
		{"vllm", "--max-num-seqs 64 --max-num-seqs", nil},
		{"vllm", "-tp 2 --tensor-parallel-size 8", nil},
	}
	for _, c := range cases {
		req := StandaloneStartRequest{ContextSize: 4096, GPULayers: c.gpu, ExtraArgs: strings.Fields(c.in)}
		before := applyStandaloneArgs(Startup{Family: c.family}, req).Args
		after := applyStandaloneArgs(Startup{Family: c.family}, ParseRunParams(c.family, req).Apply(c.family, req)).Args
		if !slices.Equal(before, after) {
			t.Errorf("%s %q: launch %v became %v", c.family, c.in, before, after)
		}
	}
	p := ParseRunParams("llama-cpp", StandaloneStartRequest{ExtraArgs: strings.Fields("-fa on -fa off")})
	if p.FlashAttn != "off" || len(p.ExtraArgs) != 0 {
		t.Fatalf("last -fa should win and consume the group: %+v", p)
	}
}

func TestParseDrawerRunParamsKeepsPerOccurrenceLifting(t *testing.T) {
	cases := []struct{ family, in, fa, kv, rest, composed string }{
		{"llama-cpp", "-fa", "on", "", "", "-fa on"},
		{"llama-cpp", "-fa off -fa on", "on", "", "-fa off", "-fa on -fa off"},
		{"llama-cpp", "-fa on -fa off", "on", "", "-fa off", "-fa on -fa off"},
		{"llama-cpp", "-fa -fa off", "on", "", "-fa off", "-fa on -fa off"},
		{"llama-cpp", "-ctk q8_0 -ctv q8_0 -ctk q8_0", "", "", "-ctk q8_0 -ctv q8_0 -ctk q8_0", "-ctk q8_0 -ctv q8_0 -ctk q8_0"},
		{"llama-cpp", "-ctk f16 -ctv f16 -np 3", "", "f16", "-np 3", "-ctk f16 -ctv f16 -np 3"},
		{"vllm", "--max-num-seqs 64 --max-num-seqs=", "", "", "--max-num-seqs=", "--max-num-seqs 64 --max-num-seqs="},
	}
	for _, c := range cases {
		d := ParseDrawerRunParams(c.family, StandaloneStartRequest{ExtraArgs: strings.Fields(c.in)})
		if d.FlashAttn != c.fa || d.KVCacheType != c.kv || strings.Join(d.ExtraArgs, " ") != c.rest {
			t.Errorf("%s %q: got %+v", c.family, c.in, d)
		}
		if got := strings.Join(d.ComposeExtraArgs(c.family), " "); got != c.composed {
			t.Errorf("%s %q: composed %q", c.family, c.in, got)
		}
	}
}

func TestDropShadowedFlagsLetsFieldsWin(t *testing.T) {
	req := StandaloneStartRequest{ContextSize: 4096, GPULayers: func() *int { v := 32; return &v }(), ExtraArgs: strings.Fields("-ctk f16 -ngl= -fa -fa off --keep")}
	p := ParseRunParams("llama-cpp", req)
	if strings.Join(p.Apply("llama-cpp", req).ExtraArgs, " ") != strings.Join(req.ExtraArgs, " ") {
		t.Fatalf("plain round trip must stay lossless: %+v", p)
	}
	p.KVCacheType, p.FlashAttn = "q8_0", "on"
	out := p.DropShadowedFlags("llama-cpp", RunParamKVCacheType, RunParamFlashAttn).Apply("llama-cpp", req)
	if got := strings.Join(out.ExtraArgs, " "); got != "-fa on -ctk q8_0 -ctv q8_0 -ngl= --keep" {
		t.Fatalf("shadowed flags kept: %q", got)
	}
	if again := ParseRunParams("llama-cpp", out); again.KVCacheType != "q8_0" || again.FlashAttn != "on" || *again.GPULayers != 32 {
		t.Fatalf("re-parse lost overrides: %+v", again)
	}
}

func TestWithTierStripsTierOwnedLeftovers(t *testing.T) {
	req := StandaloneStartRequest{ContextSize: 4096, ExtraArgs: strings.Fields("-ctk q4_0 --keep")}
	p := ParseRunParams("llama-cpp", req).WithTier("llama-cpp", RunParamsTierBalanced)
	if got := strings.Join(p.Apply("llama-cpp", req).ExtraArgs, " "); got != "--keep" {
		t.Fatalf("balanced kept %q", got)
	}
	vreq := StandaloneStartRequest{ContextSize: 4096, ExtraArgs: strings.Fields("-tp 3 --max-num-seqs")}
	if got := strings.Join(ParseRunParams("vllm", vreq).WithTier("vllm", RunParamsTierMemory).Apply("vllm", vreq).ExtraArgs, " "); got != "--gpu-memory-utilization 0.85 --tensor-parallel-size 3 --kv-cache-dtype fp8 --max-num-seqs 16" {
		t.Fatalf("memory tier vllm %q", got)
	}
	if got := strings.Join(ParseRunParams("vllm", vreq).WithTier("vllm", RunParamsTierBalanced).Apply("vllm", vreq).ExtraArgs, " "); got != "" {
		t.Fatalf("balanced tier vllm %q", got)
	}
}

func TestDropShadowedFlagsKeepsUnchangedBaseFlags(t *testing.T) {
	layers := 32
	req := StandaloneStartRequest{ContextSize: 4096, GPULayers: &layers, ExtraArgs: strings.Fields("-ngl auto -ctk f16")}
	base := applyStandaloneArgs(Startup{Family: "llama-cpp"}, req).Args
	p := ParseRunParams("llama-cpp", req)
	p.KVCacheType = "q8_0"
	out := applyStandaloneArgs(Startup{Family: "llama-cpp"}, p.DropShadowedFlags("llama-cpp", RunParamKVCacheType).Apply("llama-cpp", req)).Args
	if !slices.Contains(base, "auto") || !slices.Contains(out, "auto") {
		t.Fatalf("gpu layers changed: base %v candidate %v", base, out)
	}
	if got := strings.Join(out, " "); !strings.Contains(got, "-ctk q8_0 -ctv q8_0") || strings.Contains(got, "f16") {
		t.Fatalf("kv override lost: %q", got)
	}
	v := RunParams{GPUMemoryUtil: "0.8", ExtraArgs: strings.Fields("--gpu-memory-utilization=0.5 --max-num-seqs 8")}
	if got := strings.Join(v.DropShadowedFlags("vllm", RunParamGPUMemoryUtil).ComposeExtraArgs("vllm"), " "); got != "--gpu-memory-utilization 0.8 --max-num-seqs 8" {
		t.Fatalf("vllm drop %q", got)
	}
}
