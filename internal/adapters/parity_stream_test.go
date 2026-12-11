package adapters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/redaction"
)

func TestSSEDecoderAndTTFTWhitespaceNuance(t *testing.T) {
	// 1) SSEDecoder incremental UTF-8 + framing contract.
	rawChunks := [][]byte{
		[]byte("data: part1 \xe4"),
		[]byte("\xb8\xad\r\ndata:  part2\r\n\r\ndata: [DONE]\n\n"),
	}
	goDec := NewSSEDecoder(SSEDecoderOptions{})
	var goEvents []string
	for _, ch := range rawChunks {
		evs, err := goDec.Feed(ch)
		if err != nil {
			t.Fatalf("SSE feed: %v", err)
		}
		goEvents = append(goEvents, evs...)
	}
	if err := goDec.Finish(); err != nil {
		t.Fatalf("SSE finish: %v", err)
	}
	wantEvents := []string{"part1 中\n part2", "[DONE]"}
	if !reflect.DeepEqual(goEvents, wantEvents) {
		t.Fatalf("SSE events got %q, want %q", goEvents, wantEvents)
	}

	// 2) TTFT whitespace nuance: identical SSE stream with whitespace-only chunk 1 and real token chunk 2.
	// Prism MUST trigger TTFT on chunk 1; Local/Lab MUST skip whitespace chunk 1 and trigger on chunk 2.
	wire := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"   \"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"sec-tok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n" +
		"data: [DONE]\n\n"

	parts := strings.SplitN(wire, "\n\n", 3)
	ps := &ResponseState{TSendNS: 50}
	pp, _ := NewPrismStreamProtocol(ps, redaction.NewRedactor("sec-tok"), nil, false, true)
	_ = pp.Accept(parts[0][6:], 100)
	_ = pp.Accept(parts[1][6:], 200)
	_ = pp.Accept("[DONE]", 200)
	goPrismChunk1 := ps.TFirstContentNS != nil && *ps.TFirstContentNS == 100 && ps.TFirstAnswerNS != nil && *ps.TFirstAnswerNS == 100

	ld, _ := NewOpenAIGenerationDecoder(strings.Repeat("0", 32), strings.Repeat("0", 32), true, 50)
	_ = ld.Feed([]byte(parts[0]+"\n\n"), 100)
	_ = ld.Feed([]byte(parts[1]+"\n\n"+parts[2]), 200)
	lr, _ := ld.Finish(200)
	goLabChunk1 := lr["t_first_content_ns"] == int64(100) || lr["t_first_answer_ns"] == int64(100)

	var tick atomic.Int64
	tick.Store(50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(wire))
	}))
	defer srv.Close()
	la, _ := NewLocalEngineAdapter(srv.URL, Options{Secret: "sec-tok", Clock: func() int64 { return tick.Add(10) }})
	defer la.Close()
	la.SetQueueReady(true)
	term, err := la.Generate(context.Background(), map[string]any{"model": "m", "messages": []any{}, "stream": true}, 5*time.Second, nil, nil)
	if err != nil {
		t.Fatalf("local generate: %v", err)
	}

	if !goPrismChunk1 {
		t.Fatalf("Prism must trigger TTFT on whitespace chunk 1: %+v", ps)
	}
	if goLabChunk1 || lr["t_first_content_ns"] != int64(200) {
		t.Fatalf("Lab must skip whitespace chunk 1 and trigger TTFT on chunk 2: %#v", lr)
	}
	if strings.Join(ps.Content, "") != "   [REDACTED]" || !ps.Redacted {
		t.Fatalf("Prism content/redacted mismatch: got=(%q,%v)", strings.Join(ps.Content, ""), ps.Redacted)
	}
	if term["content"] != "   [REDACTED]" || !la.LastState().Redacted {
		t.Fatalf("Lab content/redacted mismatch: got=(%q,%v)", term["content"], la.LastState().Redacted)
	}
}
