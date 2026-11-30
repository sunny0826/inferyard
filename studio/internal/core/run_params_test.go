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
