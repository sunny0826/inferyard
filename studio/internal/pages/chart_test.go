package pages

import (
	"math"

	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func chartSample(seq int64, metric, source string, seconds int, value *float64) core.ResourceSample {
	unit := "bytes"
	if metric == "service_cpu_percent" {
		unit = "%"
	} else if metric == "temperature" {
		unit = "celsius"
	}
	sample := core.ResourceSample{
		Source: core.ResourceSource{Metric: metric, Name: source, Unit: unit, ClockID: "clock", Collector: "fixture"},
		Utc:    time.Date(2026, 10, 14, 1, 0, seconds, 0, time.UTC).Format(time.RFC3339Nano),
		Seq:    seq, ReadStartedNs: int64(seconds+1) * 1e9, ReadFinishedNs: int64(seconds+1)*1e9 + 1e6, Value: value,
	}
	if value == nil {
		sample.MissingReason = ptr("sensor_unavailable")
	}
	return sample
}

func chartSamples() []core.ResourceSample {
	var samples []core.ResourceSample
	for i, seconds := range []int{0, 1, 9} {
		for j, item := range []struct {
			metric, source string
			value          float64
		}{
			{"system_mem_available", "fixture:available", float64(1+i/2) * 1073741824},
			{"service_rss", "fixture:rss", 536870912},
			{"service_cpu_percent", "fixture:cpu", float64(120 + i*10)},
			{"temperature", "AppleSMC:Tg0C", float64(40 + i*5)},
			{"temperature", "AppleSMC:Tp0C", float64(60 + i*5)},
		} {
			value := ptr(item.value)
			if i == 1 {
				value = nil
			}
			samples = append(samples, chartSample(int64(i*5+j+1), item.metric, item.source, seconds, value))
		}
	}
	return samples
}

func TestResourceLineDataPreservesSourceGapsAndUnits(t *testing.T) {
	groups := resourceSeriesData(chartSamples())
	if len(groups) != 5 {
		t.Fatal("sensor sources merged", groups)
	}
	for _, group := range groups {
		data := resourceLineData(group, ui.Hex("#123456"))
		values := data.Series[0].Values
		if len(values) != 3 || !math.IsNaN(values[1]) || data.Labels[2] != "00:09" {
			t.Fatal("lost source gap or elapsed time", data)
		}
		if group.source.Metric == "system_mem_available" && (values[0] != 1 || values[2] != 2) {
			t.Fatal("memory units", values)
		}
		if group.source.Name == "AppleSMC:Tp0C" && values[2] != 70 {
			t.Fatal("mixed temperature sources", values)
		}
	}
	if finite(nil) || finite(ptr(math.NaN())) || finite(ptr(math.Inf(1))) {
		t.Fatal("missing / non-finite point accepted")
	}
}

func TestResourceViewDropsPureMissingWDDMAndPendingPlaceholdersUseEmDash(t *testing.T) {
	wddm0 := chartSample(1, "service_gpu_memory", "nvidia-smi:query-compute-apps:used_memory", 0, ptr(0.0))
	wddm1 := chartSample(2, "service_gpu_memory", "nvidia-smi:query-compute-apps:used_memory", 1, nil)
	wddm1.MissingReason = ptr("per_process_memory_unavailable")
	rss := chartSample(3, "service_rss", "psutil:Process.memory_info:rss", 1, ptr(float64(2<<30)))
	avail := chartSample(4, "system_mem_available", "psutil:virtual_memory:available", 1, ptr(float64(8<<30)))

	s := &viewState{}
	series, selected := s.cachedResourceSeries("win-task", []core.ResourceSample{wddm0, wddm1, rss, avail})
	if hasResourceMetric(series, "service_gpu_memory") || hasResourceMetric(series, "service_cpu_percent") || hasResourceMetric(series, "temperature") {
		t.Fatalf("expected unmeasured Windows metrics hidden, got series=%+v", series)
	}
	if !hasResourceMetric(series, "service_rss") || !hasResourceMetric(series, "system_mem_available") {
		t.Fatalf("expected measured Windows memory metrics visible, got series=%+v", series)
	}
	if len(selected) != 2 {
		t.Fatalf("expected pure-missing WDDM series excluded from raw sample table, got %d samples: %+v", len(selected), selected)
	}

	pending := core.CaseProgress{CaseId: "c1", State: "pending"}
	if got := caseQuality(pending); got != "—" {
		t.Fatalf("pending caseQuality = %q, want —", got)
	}
	if got := optionalText(pending.Category); got != "—" {
		t.Fatalf("pending category = %q, want —", got)
	}
	if got := formatDurationMs(nil); got != "—" {
		t.Fatalf("nil duration = %q, want —", got)
	}
	if got := deviceLabel("windows_wmi_32bit_cap"); got == "windows_wmi_32bit_cap" || got == "" {
		t.Fatalf("windows_wmi_32bit_cap not localized: %q", got)
	}
	for _, code := range []string{"permission_denied", "smc_read_unavailable", "invalid_memory_value", "invalid_sensor_value", "overlapping_counter_reads"} {
		if got := formatResourceMissingReason(nil, ptr(code)); got == code || got == "" {
			t.Fatalf("missing reason %q was not localized: %q", code, got)
		}
	}
	noSMI := emptyGPUReasonLabel(nil, deviceObject{"reason": "nvidia_smi_not_found", "vendor_reasons": map[string]any{"amd": "no_amd_devices"}})
	drvFail := emptyGPUReasonLabel(nil, deviceObject{"reason": "nvidia_driver_query_failed"})
	amdTimeout := emptyGPUReasonLabel(nil, deviceObject{"reason": "nvidia_smi_not_found", "vendor_reasons": map[string]any{"amd": "probe_timeout"}})
	if noSMI == "" || drvFail == "" || amdTimeout == "" || noSMI == drvFail || noSMI == amdTimeout {
		t.Fatalf("emptyGPUReasonLabel collapsed distinct GPU reasons: noSMI=%q drvFail=%q amdTimeout=%q", noSMI, drvFail, amdTimeout)
	}
}
