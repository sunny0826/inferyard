package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type nodeFakeEngineState struct {
	opts         fakeServerOpts
	chatTemplate string
	mu           sync.Mutex
	params       map[string]any
}

func serveNodeFakeEngine(args []string) {
	if slices.Contains(args, "--version") {
		fmt.Println("prism-b10743-adfffbe")
		os.Exit(0)
	}
	o := parseFakeServerOpts(args, "8080", 4096)
	if o.alias == "" && o.modelPath != "" {
		o.alias = strings.TrimSuffix(filepath.Base(o.modelPath), filepath.Ext(o.modelPath))
	}
	chatTemplate := "{{ messages }}"
	if o.tmplFile != "" {
		if raw, err := os.ReadFile(o.tmplFile); err == nil {
			chatTemplate = string(raw)
		}
	}
	st := &nodeFakeEngineState{
		opts:         o,
		chatTemplate: chatTemplate,
		params:       DefaultGeneration(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, map[string]any{"status": "ok"}) })
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = fmt.Fprint(w, "llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n")
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"data": []map[string]any{{"id": o.alias, "object": "model"}}})
	})
	mux.HandleFunc("/props", st.handleProps)
	mux.HandleFunc("/slots", st.handleSlots)
	mux.HandleFunc("/apply-template", st.handleApplyTemplate)
	mux.HandleFunc("/tokenize", st.handleTokenize)
	mux.HandleFunc("/v1/chat/completions", st.handleChatCompletions)
	if err := http.ListenAndServe(o.host+":"+o.port, mux); err != nil {
		os.Exit(1)
	}
}

func (s *nodeFakeEngineState) handleProps(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"build_info": fakeBuildInfo, "total_slots": 1,
		"default_generation_settings": map[string]any{"n_ctx": s.opts.nCtx},
		"model_path": s.opts.modelPath, "chat_template": s.chatTemplate,
	})
}

func (s *nodeFakeEngineState) handleSlots(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	cp := make(map[string]any, len(s.params))
	for k, v := range s.params {
		cp[k] = v
	}
	s.mu.Unlock()
	writeJSON(w, []map[string]any{{"id": 0, "is_processing": false, "n_ctx": s.opts.nCtx, "params": cp}})
}

func (s *nodeFakeEngineState) handleApplyTemplate(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	readJSON(r, &body)
	rendered := renderMessages(body["messages"])
	if len(rendered) > 1000 {
		rendered = "formal-rendered"
	}
	writeJSON(w, map[string]any{"prompt": rendered})
}

func (s *nodeFakeEngineState) handleTokenize(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	readJSON(r, &body)
	content, _ := body["content"].(string)
	n := max(1, tokenCount(content))
	if content == "formal-rendered" {
		n = 100
	}
	toks := make([]int, n)
	for i := range toks {
		toks[i] = i
	}
	writeJSON(w, map[string]any{"tokens": toks})
}

func (s *nodeFakeEngineState) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	readJSON(r, &body)
	s.mu.Lock()
	for k, v := range body {
		s.params[k] = v
	}
	s.mu.Unlock()
	rendered := renderMessages(body["messages"])
	maxTok, _ := body["max_tokens"].(float64)
	promptN := max(1, tokenCount(rendered))
	if len(rendered) > 1000 {
		promptN = 100
	}
	outText := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><circle cx="50" cy="50" r="40"/></svg>`
	compN, finishReason := tokenCount(outText), "stop"
	if int(maxTok) == 256 {
		outText, compN, finishReason = "fixture", 256, "length"
	}
	usage := map[string]any{"prompt_tokens": promptN, "completion_tokens": compN}
	timings := map[string]any{"cache_n": 0, "prompt_n": promptN, "prompt_ms": 400.0, "predicted_n": compN, "predicted_ms": 500.0}
	if stream, _ := body["stream"].(bool); stream {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, map[string]any{
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": outText}, "finish_reason": finishReason}},
			"usage": usage, "timings": timings,
		})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	writeJSON(w, map[string]any{
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": outText}, "finish_reason": finishReason}},
		"usage": usage, "timings": timings,
	})
}
