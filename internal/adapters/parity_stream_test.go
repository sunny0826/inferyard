package adapters

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/redaction"
)

func TestParitySSEDecoderAndTTFTWhitespaceNuance(t *testing.T) {
	// 1) SSEDecoder incremental UTF-8 + framing parity.
	rawChunks := [][]byte{
		[]byte("data: part1 \xe4"),
		[]byte("\xb8\xad\r\ndata:  part2\r\n\r\ndata: [DONE]\n\n"),
	}
	b64Chunks := make([]string, len(rawChunks))
	for i, ch := range rawChunks {
		b64Chunks[i] = base64.StdEncoding.EncodeToString(ch)
	}
	pySSE := runPythonAdapterParity[[]string](t, `
import base64, json, sys
from inferyard.adapters.http_stream import SSEDecoder
d = SSEDecoder()
events = []
for b64 in json.load(sys.stdin):
    events.extend(d.feed(base64.b64decode(b64)))
d.finish()
json.dump(events, sys.stdout, ensure_ascii=False)
`, b64Chunks)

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
	if !reflect.DeepEqual(goEvents, pySSE) {
		t.Fatalf("SSE events got %q, want %q", goEvents, pySSE)
	}

	// 2) TTFT whitespace parity: identical SSE stream with whitespace-only chunk 1 and real token chunk 2.
	// Prism MUST trigger TTFT on chunk 1; Local/Lab MUST skip whitespace chunk 1 and trigger on chunk 2.
	wire := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"   \"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"sec-tok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n" +
		"data: [DONE]\n\n"

	pyTTFT := runPythonAdapterParity[struct {
		PrismFirstOnChunk1 bool   `json:"prism_first_on_chunk1"`
		LabFirstOnChunk1   bool   `json:"lab_first_on_chunk1"`
		PrismContent       string `json:"prism_content"`
		LabContent         string `json:"lab_content"`
		PrismRedacted      bool   `json:"prism_redacted"`
		LabRedacted        bool   `json:"lab_redacted"`
	}](t, `
import asyncio, json, sys, httpx
from inferyard.adapters.prism import ResponseState, StreamProtocol
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.contracts.redaction import Redactor

wire = json.load(sys.stdin)["wire"]
p1, p2, p3 = wire.split("\n\n", 2)
c1, c2 = (p1 + "\n\n").encode(), (p2 + "\n\n" + p3).encode()

ps = ResponseState(50)
pp = StreamProtocol(ps, Redactor(["sec-tok"]), lambda *a: None)
pp.accept(p1[6:], 100)
pp.accept(p2[6:], 200)
pp.accept("[DONE]", 200)

ld = OpenAIGenerationDecoder("0"*32, "0"*32, streaming=True, t_send_ns=50)
ld.feed(c1, observed_ns=100)
ld.feed(c2, observed_ns=200)
lr = ld.finish(observed_ns=200)

async def run_local():
    from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
    a = LocalEngineAdapter("http://127.0.0.1:1", secret="sec-tok", transport=httpx.MockTransport(lambda req: httpx.Response(200, content=wire.encode())))
    a.queue_ready = True
    try:
        term = await a.generate({"model":"m","messages":[],"stream":True}, 5)
        return term["content"], a.last_state.redacted
    finally:
        await a.close()

lab_content, lab_redacted = asyncio.run(run_local())
json.dump({
    "prism_first_on_chunk1": ps.t_first_content_ns == 100 and ps.t_first_answer_ns == 100,
    "lab_first_on_chunk1": lr["t_first_content_ns"] == 100 or lr["t_first_answer_ns"] == 100,
    "prism_content": "".join(ps.content),
    "lab_content": lab_content,
    "prism_redacted": ps.redacted,
    "lab_redacted": lab_redacted,
}, sys.stdout)
`, map[string]any{"wire": wire})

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

	if goPrismChunk1 != pyTTFT.PrismFirstOnChunk1 || !goPrismChunk1 {
		t.Fatalf("Prism whitespace TTFT mismatch: go=%v py=%v", goPrismChunk1, pyTTFT.PrismFirstOnChunk1)
	}
	if goLabChunk1 != pyTTFT.LabFirstOnChunk1 || goLabChunk1 {
		t.Fatalf("Lab whitespace TTFT mismatch: go=%v py=%v", goLabChunk1, pyTTFT.LabFirstOnChunk1)
	}
	if strings.Join(ps.Content, "") != pyTTFT.PrismContent || ps.Redacted != pyTTFT.PrismRedacted {
		t.Fatalf("Prism content/redacted mismatch: go=(%q,%v) py=(%q,%v)", strings.Join(ps.Content, ""), ps.Redacted, pyTTFT.PrismContent, pyTTFT.PrismRedacted)
	}
	if term["content"] != pyTTFT.LabContent || la.LastState().Redacted != pyTTFT.LabRedacted {
		t.Fatalf("Lab content/redacted mismatch: go=(%q,%v) py=(%q,%v)", term["content"], la.LastState().Redacted, pyTTFT.LabContent, pyTTFT.LabRedacted)
	}
}
