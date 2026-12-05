//go:build ui_debug && !release

package pages

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxPreviewClockScale = 20.0

// previewClockScale reads INFERYARD_DEBUG_CLOCK_SCALE (ui_debug && !release only),
// clamping valid values to [1, 20] so native UI tests can accelerate simulated waits.
func previewClockScale() float64 {
	raw := strings.TrimSpace(os.Getenv("INFERYARD_DEBUG_CLOCK_SCALE"))
	if raw == "" {
		return 1.0
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 1.0 {
		return 1.0
	}
	if v > maxPreviewClockScale {
		return maxPreviewClockScale
	}
	return v
}

type previewEvent struct {
	at         time.Duration
	generation int
	group      string
	apply      func()
}

func (p *previewSession) after(group string, delay time.Duration, apply func()) {
	p.jobs = append(p.jobs, previewEvent{p.clock + delay, p.generation, group, apply})
}

func (p *previewSession) cancelEvents(group string) {
	p.jobs = slices.DeleteFunc(p.jobs, func(event previewEvent) bool { return event.group == group })
}

func (p *previewSession) advance(delta time.Duration) {
	if p.ctx.Err() != nil || delta < 0 {
		return
	}
	target := p.clock + delta
	for {
		if p.ctx.Err() != nil {
			return
		}
		next := -1
		for i, event := range p.jobs {
			if event.at <= target && (next == -1 || event.at < p.jobs[next].at) {
				next = i
			}
		}
		if next == -1 {
			break
		}
		event := p.jobs[next]
		p.jobs = slices.Delete(p.jobs, next, next+1)
		p.clock = event.at
		if event.generation == p.generation {
			event.apply()
		}
	}
	p.clock = target
	if p.state.detailID != "" {
		p.state.detail = p.detail(p.state.detailID)
	}
	if active := p.state.running(); active != nil {
		p.state.activeRunDetail = p.detail(active.TaskId)
	} else {
		p.state.activeRunDetail = nil
		if p.state.detailID == "" {
			p.state.syncViewedDetailTask("")
		}
	}
}

func (p *previewSession) runClock() {
	scale := previewClockScale()
	interval := 100 * time.Millisecond
	if scale > 1.0 {
		interval = 25 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case now := <-ticker.C:
			p.win.Update(func() {
				if p.ctx.Err() != nil || !now.After(p.lastTick) {
					return
				}
				elapsed := now.Sub(p.lastTick)
				if scale > 1.0 {
					elapsed = time.Duration(float64(elapsed) * scale)
				}
				p.advance(elapsed)
				p.lastTick = now
			})
		}
	}
}

func (p *previewSession) nextID(kind string) string {
	p.serial++
	return fmt.Sprintf("preview-%s-%03d", kind, p.serial)
}

func (p *previewSession) now() time.Time {
	return time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC).Add(p.clock)
}

func (p *previewSession) timestamp() string {
	return p.now().Format(time.RFC3339Nano)
}

func (p *previewSession) takeFailure() bool {
	fail := p.failNext
	p.failNext = false
	return fail
}
