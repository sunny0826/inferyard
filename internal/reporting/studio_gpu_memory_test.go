package reporting

import "testing"

func gpuSample(phase string, value any) map[string]any {
	return map[string]any{
		"metric_name": "service_gpu_memory", "phase": phase, "clock_id": "c",
		"source": "nvidia-smi:query-compute-apps:used_memory", "unit": "bytes", "value": value,
	}
}

func TestDashboardSampledPeakGPUMemory(t *testing.T) {
	rss := map[string]any{"metric_name": "service_rss", "phase": "formal", "clock_id": "c", "source": "psutil", "value": int64(4 << 30)}
	dash := DashboardView(map[string]any{}, nil, []map[string]any{
		rss, gpuSample("formal", int64(5<<30)), gpuSample("formal", int64(6<<30)), gpuSample("formal", nil), gpuSample("residual", int64(9<<30)),
	})
	if dash["sampled_peak_gpu_memory_bytes"] != float64(6<<30) || dash["sampled_peak_gpu_memory_reason"] != nil {
		t.Fatalf("gpu peak = %v (%v)", dash["sampled_peak_gpu_memory_bytes"], dash["sampled_peak_gpu_memory_reason"])
	}
	if dash["sampled_peak_rss_bytes"] != float64(4<<30) {
		t.Fatalf("rss peak changed: %v", dash["sampled_peak_rss_bytes"])
	}

	dash = DashboardView(map[string]any{}, nil, []map[string]any{rss})
	if dash["sampled_peak_gpu_memory_bytes"] != nil || dash["sampled_peak_gpu_memory_reason"] != "resource_samples_missing" {
		t.Fatalf("no GPU samples: %v (%v)", dash["sampled_peak_gpu_memory_bytes"], dash["sampled_peak_gpu_memory_reason"])
	}
}

func TestValidateStudioGPUMemoryPair(t *testing.T) {
	base := func(extra map[string]any) map[string]any {
		dash := map[string]any{
			"quality":                         map[string]any{"numerator": int64(0), "denominator": int64(0), "excluded": int64(0), "complete": false, "reason": "x"},
			"latency":                         map[string]any{"sample_count": int64(0), "excluded": int64(0)},
			"sampled_peak_rss_bytes":          nil,
			"sampled_peak_rss_reason":         "resource_samples_missing",
			"sampled_minimum_available_bytes": nil,
			"minimum_available_reason":        "resource_samples_missing",
		}
		for k, v := range extra {
			dash[k] = v
		}
		return map[string]any{"dashboard": dash, "requests": []any{}}
	}
	cases := []struct {
		name  string
		extra map[string]any
		ok    bool
	}{
		{"legacy absent", nil, true},
		{"value", map[string]any{"sampled_peak_gpu_memory_bytes": float64(1), "sampled_peak_gpu_memory_reason": nil}, true},
		{"missing with reason", map[string]any{"sampled_peak_gpu_memory_bytes": nil, "sampled_peak_gpu_memory_reason": "resource_samples_missing"}, true},
		{"value without reason key", map[string]any{"sampled_peak_gpu_memory_bytes": float64(1)}, false},
		{"null without reason", map[string]any{"sampled_peak_gpu_memory_bytes": nil, "sampled_peak_gpu_memory_reason": nil}, false},
		{"value and reason", map[string]any{"sampled_peak_gpu_memory_bytes": float64(1), "sampled_peak_gpu_memory_reason": "x"}, false},
	}
	for _, tc := range cases {
		err := validateStudioRunSemantics(base(tc.extra), "runs[0]")
		if (err == nil) != tc.ok {
			t.Fatalf("%s: err=%v", tc.name, err)
		}
	}
}
