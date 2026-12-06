package pages

import (
	"context"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

type speedBackend interface {
	StartContextSpeed(core.StartContextSpeedRequest) (core.RunTask, *core.ApiError)
	CancelRun(string) (core.RunTask, *core.ApiError)
	ReadContextSpeed(context.Context, string) (inferyard.ContextSpeedResult, *core.ApiError)
}

func startSpeedFlow(backend speedBackend, request core.StartContextSpeedRequest) (*speedTask, *core.ApiError) {
	task, e := backend.StartContextSpeed(request)
	if e != nil {
		return nil, e
	}
	return speedFromTask(task), nil
}

func cancelSpeedFlow(backend speedBackend, id string) *core.ApiError {
	_, e := backend.CancelRun(id)
	return e
}

func preserveSpeedResult(prev, next *speedTask) {
	if prev != nil && prev.result != nil && next.result == nil {
		next.result, next.samples, next.summary = prev.result, prev.samples, prev.summary
	}
}

func (s *viewState) loadSpeedTaskAsync(selected *speedTask, syncRead bool, fetch func() (inferyard.ContextSpeedResult, *core.ApiError)) {
	w := s.ensureSpeedWorkspace()
	cp := *selected
	cp.samples, cp.summary, cp.result = nil, nil, nil
	apply := func(res inferyard.ContextSpeedResult, e *core.ApiError) {
		w.reading = false
		if e != nil {
			errCopy := *e
			w.readErr = &errCopy
			w.readError = formatSpeedErrorText(e)
			return
		}
		w.readErr = nil
		applySpeedResult(&cp, res)
		w.opened = &cp
	}
	if syncRead || (s.win == nil && s.updateWindow == nil) {
		w.opened, w.readError, w.readErr, w.reading = &cp, "", nil, false
		apply(fetch())
		return
	}
	w.readSeq++
	seq := w.readSeq
	w.opened, w.readError, w.readErr, w.reading = &cp, "", nil, true
	go func() {
		res, e := fetch()
		s.updateView(func() {
			if w.opened != nil && w.opened.id == cp.id && w.readSeq == seq {
				apply(res, e)
			}
		})
	}()
}

func (s *viewState) startSpeed() {
	w := s.speed
	if w == nil || s.speedStartBlockReason() != "" || !inferyard.ValidContextSpeedContext(w.context) {
		return
	}
	if !s.guardStandaloneForBenchmark(func() { s.startSpeed() }) {
		return
	}
	if s.simulate(previewSpeedStart{model: s.model, engine: s.engine, context: w.context}) {
		return
	}
	request := core.StartContextSpeedRequest{Model: s.model, Engine: s.engine, Context: w.context}
	s.work(func() (string, *core.ApiError) {
		task, e := startSpeedFlow(s.service, request)
		if e == nil {
			s.win.Update(func() { s.speed.current = task; s.speed.opened = nil; s.benchFlowOpen = true })
		}
		return "", e
	})
}

func (s *viewState) cancelSpeed() {
	if s.speed == nil || s.speed.current == nil {
		return
	}
	if s.speed.current.nodeID != "" {
		s.cancelRemoteSpeed(s.speed.current.nodeID, s.speed.current.id)
		return
	}
	if s.simulate(previewSpeedCancel{}) {
		return
	}
	id := s.speed.current.id
	s.work(func() (string, *core.ApiError) {
		return l10n.TR("speed.toast.cancel_requested"), cancelSpeedFlow(s.service, id)
	})
}

func speedFromTask(t core.RunTask) *speedTask {
	v := t.ContextSpeed
	r := &speedTask{id: t.TaskId, stage: speedFailed}
	if v == nil {
		r.reason = l10n.TR("speed.error.record_corrupted")
		return r
	}
	r.model, r.engine, r.context = v.Model, v.Engine, v.Context
	r.selectionModel, r.selectionEngine = v.Model, v.Engine
	r.backend = core.NormalizeComputeBackend(t.Backend)
	if v.DisplayModel != "" {
		r.model = v.DisplayModel
	}
	if v.DisplayEngine != "" {
		r.engine = v.DisplayEngine
	}
	if r.model == "" {
		r.model = l10n.TR("speed.error.model_missing")
	}
	if r.engine == "" {
		r.engine = l10n.TR("speed.error.engine_missing")
	}
	stages := map[string]speedStage{"preparing": speedPreparing, "binding": speedBinding, "planning": speedPlanning, "queued": speedQueued, "measuring": speedMeasuring, "reading": speedReading, "done": speedDone, "failed": speedFailed, "cancelled": speedCancelled}
	if stage, ok := stages[v.Stage]; ok {
		r.stage = stage
	}
	switch t.State {
	case "cancelling":
		r.stage = speedCancelling
	case "failed":
		r.stage = speedFailed
	case "cancelled":
		r.stage = speedCancelled
	}
	if v.Plan != nil {
		r.budget = v.Plan.MaxWallSeconds
	}
	if v.Completed > 0 || v.Batch != nil {
		r.completed = v.Completed
	}
	r.startedAt = emptyText(t.StartedAt)
	if t.Error != nil {
		r.reason = formatSpeedErrorText(t.Error)
	}
	return r
}

func (s *viewState) syncSpeedTasks(tasks []core.RunTask) {
	w := s.ensureSpeedWorkspace()
	var remoteHistory []*speedTask
	for _, existing := range w.history {
		if existing != nil && existing.nodeID != "" {
			remoteHistory = append(remoteHistory, existing)
		}
	}
	w.history = nil
	for _, task := range tasks {
		if task.ContextSpeed == nil {
			continue
		}
		r := speedFromTask(task)
		if w.current != nil && w.current.nodeID == "" && w.current.id == r.id {
			w.current = r
		}
		w.history = append(w.history, r)
	}
	w.history = append(w.history, remoteHistory...)
}

func (s *viewState) syncLiveSpeedCurrent(tasks []core.RunTask) {
	if s == nil || s.speed == nil || s.speed.current == nil || s.speed.current.nodeID != "" {
		return
	}
	for _, task := range tasks {
		if task.ContextSpeed != nil && task.TaskId == s.speed.current.id {
			next := speedFromTask(task)
			preserveSpeedResult(s.speed.current, next)
			s.speed.current = next
			return
		}
	}
}

func applySpeedResult(task *speedTask, result inferyard.ContextSpeedResult) {
	task.result = &result
	task.model = result.Metadata.Model.DisplayName
	task.engine = result.Metadata.Engine.Release
	task.context = result.Metadata.SelectedContextTokens
	task.samples, task.summary = nil, nil
	task.completed = result.Execution.Counts.Completed
	if task.stage != speedCancelled && result.Execution.Counts.NotExecuted+result.Execution.Counts.Cancelled+result.Execution.Counts.Invalid > 0 {
		task.stage = speedPartial
	}
	loc := l10n.CurrentLocale()
	task.reason = speedReasonsLabel(loc, result.Measurement.Reasons)
	intPtr := func(v *int64) *int {
		if v == nil {
			return nil
		}
		n := int(*v)
		return &n
	}
	for _, sample := range result.Samples {
		c := sample.Columns
		task.samples = append(task.samples, speedSample{
			context: intPtr(c.Context.Value), prompt: intPtr(c.PromptLength.Value),
			seconds: c.Time.Value, prefill: c.Prefill.Value, decode: c.Decode.Value,
			reason:  speedReasonsLabel(loc, sample.Measurement.Reasons),
			missing: speedMissingLabels(loc, c),
		})
	}
	if result.Summary != nil {
		c := result.Summary.Columns
		task.summary = &speedSample{
			context: intPtr(c.Context.Value), prompt: intPtr(c.PromptLength.Value),
			seconds: &c.Time.Median, prefill: &c.Prefill.Median, decode: &c.Decode.Median,
		}
	}
}

func humanSpeedReason(loc, code string) string {
	key := "speed.reason." + code
	if text := l10n.T(loc, key); text != key {
		return text
	}
	return code
}

func speedReasonsLabel(loc string, codes []string) string {
	reasons := make([]string, len(codes))
	for i, code := range codes {
		reasons[i] = humanSpeedReason(loc, code)
	}
	return strings.Join(reasons, l10n.T(loc, "common.list_separator"))
}

func speedMissingLabels(loc string, c inferyard.SpeedColumns) string {
	var missing []string
	for _, item := range []struct {
		metric string
		reason *string
	}{
		{"common.context", c.Context.MissingReason},
		{"speed.metric.prompt_length", c.PromptLength.MissingReason},
		{"common.metric.input_time", c.Time.MissingReason},
		{"speed.metric.prefill", c.Prefill.MissingReason},
		{"speed.metric.decode", c.Decode.MissingReason},
	} {
		if item.reason != nil {
			missing = append(missing, l10n.Tf(loc, "speed.result.missing_item",
				"metric", l10n.T(loc, item.metric), "reason", humanSpeedReason(loc, *item.reason)))
		}
	}
	return strings.Join(missing, l10n.T(loc, "common.semicolon_separator"))
}
