package pages

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func downloadDismissSignature(task core.DownloadTask) string {
	errPart := ""
	if task.Error != nil {
		errPart = task.Error.Code + "\x00" + task.Error.Message
	}
	return task.State + "\x00" + errPart
}

func (s *viewState) isDownloadDismissed(task core.DownloadTask) bool {
	if task.TaskId == "" || !terminal(task.State) || len(s.dismissedDownloadIDs) == 0 {
		return false
	}
	return s.dismissedDownloadIDs[task.TaskId] == downloadDismissSignature(task)
}

func (s *viewState) dismissDownloadTask(task core.DownloadTask) {
	if task.TaskId == "" || !terminal(task.State) {
		return
	}
	if s.dismissedDownloadIDs == nil {
		s.dismissedDownloadIDs = map[string]string{}
	}
	s.dismissedDownloadIDs[task.TaskId] = downloadDismissSignature(task)
}

func downloadFailureStageLabel(stage string) string {
	switch stage {
	case "token":
		return l10n.TR("downloads.failure_stage.token")
	case "download_open":
		return l10n.TR("downloads.failure_stage.download_open")
	case "download_body":
		return l10n.TR("downloads.failure_stage.download_body")
	case "disk_write":
		return l10n.TR("downloads.failure_stage.disk_write")
	case "checksum", "verify":
		return l10n.TR("downloads.failure_stage.checksum")
	default:
		if label := downloadStageLabel(stage); label != "" {
			return label
		}
		return stage
	}
}

func remainingDownloadErrorDetails(details map[string]any) map[string]any {
	if len(details) == 0 {
		return nil
	}
	failureStage, _ := details["failure_stage"].(string)
	extra := map[string]any{}
	for k, v := range details {
		switch k {
		case "failure_cause", "failure_stage", "blockers", "detail", "log_tail", "output_tail", "output", internalErrorScopeKey:
			continue
		}
		if k == "stage" && failureStage != "" {
			if stage, ok := v.(string); ok && stage == failureStage {
				continue
			}
		}
		if k == "reason" {
			if reason, ok := v.(string); ok && reason != "" {
				reasonKey := l10n.TR("downloads.error.reason_key")
				if label := conflictReasonLabel(reason); label != "" {
					extra[reasonKey] = label
				} else {
					extra[reasonKey] = human(reason)
				}
				continue
			}
		}
		extra[k] = v
	}
	return extra
}

type preflightBlockerItem struct {
	code          string
	message       string
	fixCommand    string
	requiredBytes *int64
	freeBytes     *int64
}

func extractPreflightBlockers(details map[string]any) []preflightBlockerItem {
	raw, ok := details["blockers"]
	if !ok || raw == nil {
		return nil
	}
	var out []preflightBlockerItem
	appendMap := func(m map[string]any) {
		msg, _ := m["message"].(string)
		code, _ := m["code"].(string)
		fix, _ := m["fix_command"].(string)
		if strings.TrimSpace(msg) == "" && strings.TrimSpace(code) == "" {
			return
		}
		out = append(out, preflightBlockerItem{
			code:          strings.TrimSpace(code),
			message:       strings.TrimSpace(msg),
			fixCommand:    strings.TrimSpace(fix),
			requiredBytes: blockerBytesPtr(m["required_bytes"]),
			freeBytes:     blockerBytesPtr(m["free_bytes"]),
		})
	}
	switch list := raw.(type) {
	case []map[string]any:
		for _, m := range list {
			appendMap(m)
		}
	case []any:
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				appendMap(m)
			}
		}
	}
	return out
}

func renderDownloadLogSnippet(c *ui.Context, caption, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Hairline).Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Control).
		Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
		if caption != "" {
			ui.Text(c, caption).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary)
		}
		ui.Text(c, body).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
	})
}

func (s *viewState) downloadErrorView(c *ui.Context, e *core.ApiError) {
	if e == nil {
		return
	}
	t := tokens(c)
	blockers := extractPreflightBlockers(e.Details)
	failureStage := strings.TrimSpace(stringDetail(e.Details, "failure_stage"))

	blockerCodes := map[string]bool{}
	blockerLines := map[string]bool{}
	for _, b := range blockers {
		if b.code != "" {
			blockerCodes[b.code] = true
		}
		if base := strings.TrimSpace(preflightBlockerBaseText(b)); base != "" {
			blockerLines[base] = true
		}
		if full := strings.TrimSpace(formatPreflightBlockerText(b)); full != "" {
			blockerLines[full] = true
		}
	}

	var message string
	var matchedKnown bool
	if e.Code == "cli_blocked" && len(blockers) > 0 && failureStage == "preflight" {
		message = human("polystrata_preflight_blocked")
		matchedKnown = true
	} else {
		message, matchedKnown = resolveErrorHeadline(e)
	}

	shownLines := map[string]bool{}
	if message != "" {
		ui.Text(c, message).TextColor(stateColor(c, stateDanger))
		shownLines[message] = true
	}
	if ctxLine := contextLimitLine(e); ctxLine != "" && !shownLines[ctxLine] {
		ui.Text(c, ctxLine).TextColor(stateColor(c, stateDanger))
		shownLines[ctxLine] = true
	}
	for _, raw := range e.Limitations {
		v := strings.TrimSpace(raw)
		if v == "" || v == e.Code || blockerCodes[v] {
			continue
		}
		line, ok := humanKnown(v)
		line = strings.TrimSpace(line)
		if !ok || line == "" || shownLines[line] || blockerLines[line] {
			continue
		}
		ui.Text(c, line).TextColor(stateColor(c, stateDanger))
		shownLines[line] = true
	}
	if cause := strings.TrimSpace(stringDetail(e.Details, "failure_cause")); cause != "" && !blockerCodes[cause] {
		line := strings.TrimSpace(human(cause))
		if line != "" && !shownLines[line] && !blockerLines[line] {
			ui.Text(c, line).TextColor(stateColor(c, stateDanger))
			shownLines[line] = true
		}
	}
	if failureStage != "" {
		ui.Text(c, trf(c, "downloads.error.failure_stage", "stage", downloadFailureStageLabel(failureStage))).
			FontSize(t.Type.Caption).
			TextColor(t.Color.FgSecondary)
	}
	seenBlockers := map[string]bool{}
	renderIdx := 0
	for _, blocker := range blockers {
		item := blocker
		text := strings.TrimSpace(formatPreflightBlockerText(item))
		dedupKey := text + "\x00" + item.fixCommand
		if text == "" || seenBlockers[dedupKey] || (item.fixCommand == "" && shownLines[text]) {
			continue
		}
		seenBlockers[dedupKey] = true
		shownLines[text] = true
		idx := renderIdx
		renderIdx++
		applyMaterial(c, ui.Column(c.Key(fmt.Sprintf("download-blocker-%d-%s", idx, item.code))).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
			ui.Text(c, text).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(stateColor(c, stateDanger))
			if item.fixCommand != "" {
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					ui.Text(c, item.fixCommand).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption)
					outlineButton(c, tr(c, "downloads.error.copy_fix_cmd")).Label(trf(c, "downloads.error.copy_fix_cmd_label", "index", strconv.Itoa(idx))).OnClick(func() {
						s.copyDownloadText(c, tr(c, "downloads.copy_subject.fix_cmd"), item.fixCommand)
					})
				})
			}
		})
	}

	detailText := strings.TrimSpace(stringDetail(e.Details, "detail"))
	if detailText == "" && matchedKnown && !isBoilerplateErrorMessage(e.Code, e.Message, e.Details) {
		detailText = strings.TrimSpace(e.Message)
	}
	if detailText != "" && !shownLines[detailText] {
		renderDownloadLogSnippet(c, "", detailText)
		shownLines[detailText] = true
	}

	logTail := strings.TrimSpace(stringDetail(e.Details, "log_tail"))
	if logTail != "" && !shownLines[logTail] {
		renderDownloadLogSnippet(c, tr(c, "services.exited.log_tail"), logTail)
		shownLines[logTail] = true
	}

	outputTail := strings.TrimSpace(stringDetail(e.Details, "output_tail"))
	if outputTail == "" {
		outputTail = strings.TrimSpace(stringDetail(e.Details, "output"))
	}
	if outputTail != "" && !shownLines[outputTail] {
		renderDownloadLogSnippet(c, tr(c, "downloads.error.output_tail"), outputTail)
		shownLines[outputTail] = true
	}

	if extra := remainingDownloadErrorDetails(e.Details); len(extra) > 0 {
		componentFoldKeyed(c, "dl-error-details-"+e.Code, tr(c, "common.error.details"), func() {
			kvview(c, "kv-error-details", extra)
		})
	}
}
