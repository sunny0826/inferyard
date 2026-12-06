package core

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/evidence"
)

func writeFinishedRun(t *testing.T, root, reason string) {
	t.Helper()
	dir := filepath.Join(root, reason)
	inputs := `{"schema_version":3,"evidence_layout_version":2,"run_id":"` + reason + `","documents":{` +
		`"run":{"payload":{"run_id":"` + reason + `","kind":"run","diagnostic":false,"relation":"initial"}},` +
		`"selection":{"payload":{"case_ids":["case-0","case-1"]}},` +
		`"bundle":{"payload":{"cases":[{"case_id":"case-0","category":"qa"},{"case_id":"case-1","category":"qa"}]}}}}`
	manifest := `{"schema_version":3,"evidence_layout_version":2,"run_id":"` + reason + `","sealed":true}`
	var events strings.Builder
	seq := 0
	line := func(kind, request, data string) {
		seq++
		fmt.Fprintf(&events, `{"seq":%d,"phase":"formal","utc":"2026-11-17T00:00:%02dZ","request_id":%s,"event_type":%q,"data":{%s}}`+"\n", seq, seq, request, kind, data)
	}
	for i := range 2 {
		req := fmt.Sprintf(`"req-%d"`, i)
		line("request_started", req, fmt.Sprintf(`"case_id":"case-%d"`, i))
		line("request_finished", req, `"execution_state":"completed"`)
		line("score", req, `"category":"qa","quality_state":"pass"`)
	}
	line("run_stopped", "null", fmt.Sprintf(`"reason":%q`, reason))
	for name, body := range map[string]string{"inputs.json": inputs, "manifest.json": manifest, "events.jsonl": events.String()} {
		mustWriteFile(t, filepath.Join(dir, name), []byte(body), 0o600)
	}
}

func TestHistoryTreatsAbnormalStopAfterLastCaseAsIncomplete(t *testing.T) {
	s := testService(t, nil)
	ws, err := canonical(t.TempDir())
	must(t, err)
	root := filepath.Join(ws, "results")
	s.settings.WorkspaceRoot = &ws
	want := map[string]struct{ completeness, status string }{
		"plan_finished":          {"complete", "complete"},
		"adapter_cleanup_failed": {"incomplete", "partial"},
		"sampler_failed":         {"incomplete", "partial"},
		"user_cancelled":         {"incomplete", "cancelled"},
	}
	for reason := range want {
		writeFinishedRun(t, root, reason)
	}
	history, apiErr := s.History()
	mustAPI(t, apiErr)
	if len(history.StandaloneRuns) != len(want) {
		t.Fatalf("history runs = %d, want %d", len(history.StandaloneRuns), len(want))
	}
	for _, run := range history.StandaloneRuns {
		reason := str(run.StopReason)
		v := want[reason]
		if str(run.Completeness) != v.completeness || run.Status != v.status {
			t.Errorf("%s: completeness=%s status=%s, want %s/%s", reason, str(run.Completeness), run.Status, v.completeness, v.status)
		}
		if run.Score == nil || run.Score.Passed != 2 || run.Score.Valid != 2 {
			t.Errorf("%s: score = %+v, want 2 of 2 counted", reason, run.Score)
			continue
		}
		if (run.Score.Rate != nil) != (v.completeness == "complete") {
			t.Errorf("%s: rate = %v, want rate only for complete run", reason, run.Score.Rate)
		}
	}
}

func scoreInputsWithCat(cat2 string) []byte {
	return []byte(`{"documents":{"selection":{"payload":{"case_ids":["case-0","case-1","case-2"]}},` +
		`"bundle":{"payload":{"cases":[{"case_id":"case-0","category":"qa"},{"case_id":"case-1","category":"qa"},{"case_id":"case-2","category":"` + cat2 + `"}]}}}}`)
}

func scoreRecords(states [][2]string) []evidence.Record {
	var records []evidence.Record
	seq := 0
	add := func(caseIndex int, kind, extra string) {
		seq++
		raw := fmt.Sprintf(`{"seq":%d,"phase":"formal","event_type":%q,"data":{"case_id":"case-%d"%s}}`, seq, kind, caseIndex, extra)
		records = append(records, evidence.Record{Seq: int64(seq), Phase: "formal", EventType: kind, Raw: []byte(raw)})
	}
	for i, pair := range states {
		add(i, "request_started", "")
		add(i, "request_finished", fmt.Sprintf(`,"execution_state":%q`, pair[0]))
		if pair[1] != "" {
			add(i, "score", fmt.Sprintf(`,"category":"qa","quality_state":%q`, pair[1]))
		}
	}
	return records
}

func TestAggregateExcludesFailedExemptCaseFromDenominator(t *testing.T) {
	in := scoreInputsWithCat("svg")
	a := newAggregate(in)
	a.events(scoreRecords([][2]string{{"completed", "pass"}, {"completed", "pass"}, {"failed", ""}}))
	if score, ok := runScore(a.Progress.Cases, caseCategories(in), true); !ok || score.Passed != 2 || score.Valid != 2 || score.Failed != 0 || score.Rate == nil || *score.Rate != 1 {
		t.Fatalf("aggregate score = %+v ok=%v", score, ok)
	}
}

func TestAggregateCountsFailedQualityCaseAndKeepsRate(t *testing.T) {
	a := newAggregate(scoreInputsWithCat("svg"))
	a.events(scoreRecords([][2]string{{"completed", "pass"}, {"completed", "pass"}, {"failed", ""}}))
	if score, ok := runScore(a.Progress.Cases, caseCategories(scoreInputsWithCat("qa")), true); !ok || score.Passed != 2 || score.Valid != 3 || score.Failed != 1 || score.Rate == nil || *score.Rate != 2.0/3.0 {
		t.Fatalf("aggregate score = %+v ok=%v", score, ok)
	}
}

func resourceRow(seq int64, metric, source string, seconds float64, value any, change func(object)) evidence.Record {
	start := int64(seconds*1e9) + 1e9
	unit := "bytes"
	if metric == "service_cpu_ticks" {
		unit = "ticks"
	} else if metric == "temperature" {
		unit = "celsius"
	}
	m := object{
		"utc": time.Unix(0, start).UTC().Format(time.RFC3339Nano), "metric_name": metric, "source": source,
		"collector": "fixture", "unit": unit, "value": value, "missing_reason": nil,
		"read_started_ns": start, "read_finished_ns": start + 1_000_000, "clock_id": "clock",
		"server_pid": 42, "process_start_ticks": 1, "boot_id": "boot", "clock_ticks_per_second": 100,
		"capture": "periodic", "phase": "formal", "request_id": "case", "raw_cpu": object{"user_ticks": value, "system_ticks": 0},
	}
	if change != nil {
		change(m)
	}
	raw, _ := json.Marshal(m)
	return evidence.Record{Seq: seq, Raw: raw}
}

func TestResourceObservationsPreserveSourcesAndTailBoundaries(t *testing.T) {
	var rows []evidence.Record
	metrics := []string{"system_mem_available", "service_rss", "service_cpu_ticks", "temperature", "temperature"}
	for cycle := range 2 {
		for i, source := range []string{"memory", "rss", "cpu", "AppleSMC:Tp0C", "AppleSMC:Tg0C"} {
			rows = append(rows, resourceRow(int64(cycle*5+i+1), metrics[i], source, float64(cycle), 100+cycle*150+i, nil))
		}
	}
	points := newAggregate(nil).resources(rows)
	if len(points) != 10 || points[3].Source.Name != "AppleSMC:Tp0C" || points[4].Source.Name != "AppleSMC:Tg0C" {
		t.Fatalf("same-time observations were merged: %+v", points)
	}
	if points[2].Value != nil || points[7].Value == nil || *points[7].Value != 150 {
		t.Fatal("single-core CPU percentage lost", points)
	}
	split := newAggregate(nil)
	var retained []ResourceSample
	for _, row := range rows {
		retained = appendResources(retained, split.resources([]evidence.Record{row}))
	}
	if !reflect.DeepEqual(retained, points) {
		t.Fatal("incremental observations differ")
	}
	missing := newAggregate(nil).resources([]evidence.Record{
		resourceRow(11, "temperature", "AppleSMC:Tp0C", 2, 99, func(m object) { m["missing_reason"] = "source_changed" }),
	})
	if len(missing) != 1 || missing[0].Value != nil || str(missing[0].MissingReason) != "source_changed" {
		t.Fatal("missing sensor became a measurement", missing)
	}
}

func TestResourceObservationsKeepServiceGPUMemory(t *testing.T) {
	gpu := func(m object) { m["collector"] = "nvidia-gpu-memory.v1" }
	points := newAggregate(nil).resources([]evidence.Record{
		resourceRow(1, "service_gpu_memory", "nvidia-smi:query-compute-apps:used_memory", 0, 4<<30, gpu),
		resourceRow(2, "service_gpu_memory", "nvidia-smi:query-compute-apps:used_memory", 1, nil, func(m object) {
			gpu(m)
			m["missing_reason"] = "per_process_memory_unavailable"
		}),
	})
	if len(points) != 2 || points[0].Source.Metric != "service_gpu_memory" || points[0].Source.Unit != "bytes" ||
		points[0].Value == nil || *points[0].Value != float64(4<<30) ||
		points[1].Value != nil || str(points[1].MissingReason) != "per_process_memory_unavailable" {
		t.Fatalf("unexpected GPU memory samples: %+v", points)
	}
}
