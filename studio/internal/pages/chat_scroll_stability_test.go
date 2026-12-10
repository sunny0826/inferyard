package pages

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
)

func TestBatch3ChatSmallUpwardScrollDuringStreaming(t *testing.T) {
	type mode struct {
		name         string
		reduceMotion bool
		instant      bool
	}
	modes := []mode{
		{name: "default"},
		{name: "reduce-motion", reduceMotion: true},
		{name: "reduce-motion-instant", reduceMotion: true, instant: true},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			s := readyState("chat")
			msgs := make([]core.ChatMessage, 0, 14)
			for i := range 12 {
				msgs = append(msgs, core.ChatMessage{
					ID:      "m-" + string(rune('a'+i)),
					Role:    "assistant",
					Status:  core.ChatStatusDone,
					Content: strings.Repeat("History paragraph line for scrolling verification.\n\n", 4),
				})
			}
			msgs = append(msgs, core.ChatMessage{
				ID:      "stream-1",
				Role:    "assistant",
				Status:  core.ChatStatusStreaming,
				Content: "Initial streaming reply paragraph.",
			})
			s.chat.sessions = []core.ChatSession{{ID: "sess-1", Messages: msgs}}
			s.chat.activeSessionID = "sess-1"
			s.chat.streamingSessionID = "sess-1"
			s.chat.streamingMsgID = "stream-1"
			s.chat.autoFollow = true

			tt := ui.NewTesterWith(func(c *ui.Context) {
				if m.instant {
					design.SetMotionInstant(c, true)
				}
				ui.Column(c).Fill().Children(func() { s.chatView(c) })
			}, 800, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: m.reduceMotion}})
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			startY := s.chat.scroll.Y
			if startY < 400 {
				t.Fatalf("expected long chat scrolled to bottom, got Y=%.1f MaxY=%.1f", startY, s.chat.scroll.MaxY)
			}

			for step := range 10 {
				tt.Scroll(400, 260, 0, -24)
				curMsgs := append([]core.ChatMessage(nil), s.chat.sessions[0].Messages...)
				curMsgs[len(curMsgs)-1].Content += "\nChunk " + string(rune('0'+step)) + " streaming text."
				s.applyChatSnapshot(core.ChatSnapshot{
					Seq:                uint64(step + 1),
					Sessions:           []core.ChatSession{{ID: "sess-1", Messages: curMsgs}},
					StreamingSessionID: "sess-1",
					StreamingMessageID: "stream-1",
				})
				tt.Advance(50 * time.Millisecond)
				tt.Frame()
			}
			if s.chat.autoFollow {
				t.Fatalf("expected autoFollow=false after small upward scrolls")
			}
			moved := startY - s.chat.scroll.Y
			if moved < 200 {
				t.Fatalf("small upward scroll swallowed: startY=%.1f endY=%.1f moved=%.1f", startY, s.chat.scroll.Y, moved)
			}

			// Actively scrolling back to the bottom re-engages autoFollow.
			tt.Scroll(400, 260, 0, s.chat.scroll.MaxY-s.chat.scroll.Y+20)
			tt.Frame()
			if !s.chat.autoFollow {
				t.Fatalf("expected autoFollow=true after scrolling back to bottom (Y=%.1f MaxY=%.1f)", s.chat.scroll.Y, s.chat.scroll.MaxY)
			}
		})
	}
}
