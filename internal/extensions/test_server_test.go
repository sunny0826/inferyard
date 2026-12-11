package extensions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
)

type fakeToolScenario struct {
	ToolName    string
	ArgsJSON    string
	FinalAnswer string
}

type fakePrismServer struct {
	srv             *httptest.Server
	slots           int
	busy            []atomic.Bool
	modelPath       string
	template        string
	generation      map[string]any
	answers         map[string]string
	tools           map[string]fakeToolScenario
	holdCancelProbe bool
	inferDelay      time.Duration
	secret          string
}

func newFakePrismServer(
	t *testing.T,
	slots int,
	modelPath, template string,
	generation map[string]any,
	answers map[string]string,
	tools map[string]fakeToolScenario,
	holdCancelProbe bool,
	inferDelay time.Duration,
	secret string,
) *fakePrismServer {
	t.Helper()
	fs := &fakePrismServer{
		slots:           slots,
		busy:            make([]atomic.Bool, slots),
		modelPath:       modelPath,
		template:        template,
		generation:      deepCopyMap(generation),
		answers:         answers,
		tools:           tools,
		holdCancelProbe: holdCancelProbe,
		inferDelay:      inferDelay,
		secret:          secret,
	}
	fs.srv = httptest.NewServer(http.HandlerFunc(fs.handle))
	t.Cleanup(fs.srv.Close)
	return fs
}

func (f *fakePrismServer) URL() string { return f.srv.URL }

func (f *fakePrismServer) slotParams() map[string]any {
	out := map[string]any{
		"n_predict": f.generation["max_tokens"],
		"stop":      f.generation["stop"],
	}
	for _, k := range adapters.GenerationNumericKeys {
		out[k] = f.generation[k]
	}
	return out
}

func (f *fakePrismServer) renderPrompt(messages []any, hasTools bool) string {
	b, _ := canonicaljson.Marshal(map[string]any{"messages": messages, "tools": hasTools}, canonicaljson.Options{})
	return "TPL:" + string(b)
}

func (f *fakePrismServer) tokenCountFor(rendered string) int64 {
	return int64(len(rendered)%40 + 5)
}

func (f *fakePrismServer) handle(w http.ResponseWriter, r *http.Request) {
	if f.secret != "" && r.Header.Get("Authorization") != "Bearer "+f.secret {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/props":
		writeJSONResp(w, map[string]any{
			"build_info":                  adapters.LlamaCppBuild,
			"total_slots":                 int64(f.slots),
			"endpoint_slots":              true,
			"model_path":                  f.modelPath,
			"chat_template":               f.template,
			"chat_template_caps":          map[string]any{"supports_tool_calls": true},
			"default_generation_settings": map[string]any{"n_ctx": int64(4096)},
		})
	case "/slots":
		rows := make([]map[string]any, f.slots)
		params := f.slotParams()
		for i := 0; i < f.slots; i++ {
			rows[i] = map[string]any{
				"id":            int64(i),
				"is_processing": f.busy[i].Load(),
				"params":        params,
			}
		}
		writeJSONResp(w, rows)
	case "/apply-template":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := anySlice(body["messages"])
		_, hasTools := body["tools"]
		writeJSONResp(w, map[string]any{"prompt": f.renderPrompt(msgs, hasTools)})
	case "/tokenize":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := f.tokenCountFor(asString(body["content"]))
		ids := make([]int64, n)
		for i := range ids {
			ids[i] = int64(i + 1)
		}
		writeJSONResp(w, map[string]any{"tokens": ids})
	case "/v1/chat/completions":
		f.handleChatCompletion(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakePrismServer) handleChatCompletion(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	slot := 0
	if s64, ok := strictInt64(body["id_slot"]); ok && s64 >= 0 && int(s64) < f.slots {
		slot = int(s64)
	}
	f.busy[slot].Store(true)
	defer f.busy[slot].Store(false)

	stream := asBool(body["stream"])
	msgs, _ := anySlice(body["messages"])
	_, hasTools := body["tools"]
	inTokens := f.tokenCountFor(f.renderPrompt(msgs, hasTools))

	if stream && !hasTools && f.holdCancelProbe {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		return
	}
	if f.inferDelay > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(f.inferDelay):
		}
	}
	if stream && hasTools {
		f.writeToolSSE(w, msgs, inTokens)
		return
	}
	userPrompt := ""
	if len(msgs) > 0 {
		userPrompt = asString(asMap(msgs[0])["content"])
	}
	answer := f.answers[userPrompt]
	if answer == "" {
		answer = "北京"
	}
	if stream {
		f.writeTrialSSE(w, answer, inTokens)
		return
	}
	writeJSONResp(w, map[string]any{
		"choices": []any{map[string]any{
			"index":         int64(0),
			"finish_reason": "stop",
			"message":       map[string]any{"role": "assistant", "content": answer},
		}},
		"usage": map[string]any{"prompt_tokens": inTokens, "completion_tokens": int64(4)},
	})
}

func (f *fakePrismServer) writeToolSSE(w http.ResponseWriter, msgs []any, inTokens int64) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	userPrompt := asString(asMap(msgs[0])["content"])
	sc := f.tools[userPrompt]
	lastRole := asString(asMap(msgs[len(msgs)-1])["role"])
	if lastRole != "tool" {
		mid := len(sc.ArgsJSON) / 2
		writeSSEJSON(w, map[string]any{
			"choices": []any{map[string]any{
				"index": int64(0),
				"delta": map[string]any{
					"tool_calls": []any{map[string]any{
						"index": int64(0), "id": "call-1", "type": "function",
						"function": map[string]any{"name": sc.ToolName, "arguments": sc.ArgsJSON[:mid]},
					}},
				},
			}},
		})
		writeSSEJSON(w, map[string]any{
			"choices": []any{map[string]any{
				"index":         int64(0),
				"finish_reason": "tool_calls",
				"delta": map[string]any{
					"tool_calls": []any{map[string]any{
						"index":    int64(0),
						"function": map[string]any{"arguments": sc.ArgsJSON[mid:]},
					}},
				},
			}},
			"usage": map[string]any{"prompt_tokens": inTokens, "completion_tokens": int64(6)},
		})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	writeSSEJSON(w, map[string]any{
		"choices": []any{map[string]any{
			"index":         int64(0),
			"finish_reason": "stop",
			"delta":         map[string]any{"content": sc.FinalAnswer},
		}},
		"usage": map[string]any{"prompt_tokens": inTokens, "completion_tokens": int64(2)},
	})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

func (f *fakePrismServer) writeTrialSSE(w http.ResponseWriter, answer string, inTokens int64) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	writeSSEJSON(w, map[string]any{
		"choices": []any{map[string]any{
			"index": int64(0),
			"delta": map[string]any{"content": answer},
		}},
	})
	writeSSEJSON(w, map[string]any{
		"choices": []any{map[string]any{
			"index":         int64(0),
			"finish_reason": "stop",
			"delta":         map[string]any{},
		}},
		"usage": map[string]any{"prompt_tokens": inTokens, "completion_tokens": int64(4)},
		"timings": map[string]any{
			"cache_n": int64(0), "prompt_n": inTokens, "predicted_n": int64(4),
			"prompt_ms": 5.0, "predicted_ms": 10.0,
		},
	})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

func writeJSONResp(w http.ResponseWriter, v any) {
	raw, _ := canonicaljson.Marshal(v, canonicaljson.Options{})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func writeSSEJSON(w http.ResponseWriter, v any) {
	raw, _ := canonicaljson.Marshal(v, canonicaljson.Options{})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", string(raw))
}
