package pages

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const internalErrorScopeKey = "ui_error_scope"

func humanKnownFor(locale, code string) (string, bool) {
	if key, ok := localEngineErrorKeys[code]; ok {
		return l10n.T(locale, key), true
	}
	if key, ok := knownErrorKeys[code]; ok {
		return l10n.T(locale, key), true
	}
	return "", false
}

func stringDetail(details map[string]any, key string) string {
	if len(details) == 0 {
		return ""
	}
	v, _ := details[key].(string)
	return v
}

func detailInt64(details map[string]any, key string) (int64, bool) {
	if len(details) == 0 {
		return 0, false
	}
	raw, ok := details[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n, true
		}
		if f, err := v.Float64(); err == nil {
			return int64(f), true
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func contextLimitLine(e *core.ApiError) string {
	if e == nil {
		return ""
	}
	if e.Code != "model_context_unsupported" && !slices.Contains(e.Limitations, "model_context_unsupported") {
		return ""
	}
	reqCtx, okReq := detailInt64(e.Details, "requested_context_size")
	maxCtx, okMax := detailInt64(e.Details, "max_context_size")
	if !okReq || !okMax || reqCtx <= 0 || maxCtx <= 0 {
		return ""
	}
	return l10n.TRf(
		"err.model_context_unsupported_detail",
		"requested", strconv.FormatInt(reqCtx, 10),
		"max", strconv.FormatInt(maxCtx, 10),
	)
}

func isBoilerplateErrorMessage(code, rawMsg string, details map[string]any) bool {
	msg := strings.TrimSpace(rawMsg)
	if msg == "" || msg == code {
		return true
	}
	reason := strings.TrimSpace(stringDetail(details, "reason"))
	scope := strings.TrimSpace(stringDetail(details, internalErrorScopeKey))
	ver := strings.TrimPrefix(core.Version, "v")
	for _, loc := range []string{"", l10n.LanguageEn, l10n.LanguageZhHans} {
		if known, ok := humanKnownFor(loc, code); ok && msg == strings.TrimSpace(known) {
			return true
		}
		if code != "" {
			if coreMsg := strings.TrimSpace(l10n.T(loc, "core.err."+code)); coreMsg != "" && msg == coreMsg {
				return true
			}
		}
		if code == "conflict" && reason != "" {
			if lbl := strings.TrimSpace(conflictReasonLabelFor(loc, reason)); lbl != "" && msg == lbl {
				return true
			}
			if reason == "output_exists" && msg == strings.TrimSpace(l10n.T(loc, "core.err.output_exists")) {
				return true
			}
		}
		if scope == "node_upgrade" {
			if key, ok := nodeUpgradeErrorKeys[code]; ok {
				base := strings.TrimSpace(l10n.Tf(loc, key, "version", ver))
				if msg == base {
					return true
				}
				if d := strings.TrimSpace(stringDetail(details, "detail")); d != "" {
					combined := strings.TrimSpace(l10n.Tf(loc, "nodes.lib.dl_error_detail", "reason", base, "detail", d))
					if msg == combined {
						return true
					}
				}
			}
		}
	}
	return false
}

func resolveErrorHeadline(e *core.ApiError) (string, bool) {
	if e == nil {
		return "", false
	}
	if stringDetail(e.Details, internalErrorScopeKey) == "node_upgrade" {
		if key, ok := nodeUpgradeErrorKeys[e.Code]; ok {
			return l10n.TRf(key, "version", strings.TrimPrefix(core.Version, "v")), true
		}
	}
	if e.Code == "conflict" {
		if reason := strings.TrimSpace(stringDetail(e.Details, "reason")); reason != "" {
			if label := conflictReasonLabel(reason); label != "" {
				return label, true
			}
		}
	}
	if msg, ok := humanKnown(e.Code); ok {
		return msg, true
	}
	if trimmed := strings.TrimSpace(e.Message); trimmed != "" && trimmed != e.Code {
		return trimmed, false
	}
	return human(e.Code), false
}

func resolveErrorHeadlineText(e *core.ApiError) string {
	headline, _ := resolveErrorHeadline(e)
	return headline
}

func resolveErrorBannerParts(e *core.ApiError) (headline string, extraLines []string, detailText string, logTailText string) {
	if e == nil {
		return "", nil, "", ""
	}
	var matchedKnown bool
	headline, matchedKnown = resolveErrorHeadline(e)
	seen := map[string]bool{headline: true}
	if ctxLine := contextLimitLine(e); ctxLine != "" && !seen[ctxLine] {
		seen[ctxLine] = true
		extraLines = append(extraLines, ctxLine)
	}
	for _, v := range e.Limitations {
		if v == e.Code {
			continue
		}
		if msg, ok := humanKnown(v); ok && !seen[msg] {
			seen[msg] = true
			extraLines = append(extraLines, msg)
		}
	}
	detailText = strings.TrimSpace(stringDetail(e.Details, "detail"))
	logTailText = strings.TrimSpace(stringDetail(e.Details, "log_tail"))
	if matchedKnown && detailText == "" && !isBoilerplateErrorMessage(e.Code, e.Message, e.Details) {
		distinct := strings.TrimSpace(e.Message)
		if distinct != "" && !seen[distinct] {
			detailText = distinct
		}
	}
	return headline, extraLines, detailText, logTailText
}

func formatSpeedErrorText(e *core.ApiError) string {
	if e == nil {
		return ""
	}
	headline, extraLines, detailText, _ := resolveErrorBannerParts(e)
	sep := l10n.TR("common.list_separator")
	parts := make([]string, 0, 2+len(extraLines))
	if headline != "" {
		parts = append(parts, headline)
	}
	parts = append(parts, extraLines...)
	if detailText != "" && detailText != headline {
		parts = append(parts, detailText)
	}
	return strings.Join(parts, sep)
}

func formatErrorDiagnostics(e *core.ApiError, customHeadline string) string {
	if e == nil {
		return ""
	}
	headline, extraLines, detailText, logTailText := resolveErrorBannerParts(e)
	if strings.TrimSpace(customHeadline) != "" {
		headline = strings.TrimSpace(customHeadline)
	}
	var lines []string
	if headline != "" {
		lines = append(lines, headline)
	}
	if e.Code != "" {
		lines = append(lines, "code: "+e.Code)
	}
	if len(e.Limitations) > 0 {
		lines = append(lines, "limitations: "+strings.Join(e.Limitations, ", "))
	}
	for _, line := range extraLines {
		if line != "" && line != headline {
			lines = append(lines, line)
		}
	}
	if detailText != "" {
		lines = append(lines, "detail:\n"+detailText)
	}
	if logTailText != "" {
		lines = append(lines, "log_tail:\n"+logTailText)
	}
	return strings.Join(lines, "\n")
}
