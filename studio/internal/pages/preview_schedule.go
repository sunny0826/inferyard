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

	"github.com/egoist/mygo"
)

const maxPreviewClockScale = 20.0

func previewClockScale() float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("INFERYARD_DEBUG_CLOCK_SCALE")), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 1.0 {
		return 1.0
	}
	return min(v, maxPreviewClockScale)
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
	p.jobs = slices.DeleteFunc(p.jobs, func(e previewEvent) bool { return e.group == group })
}

func (p *previewSession) advance(delta time.Duration) bool {
	if p.ctx.Err() != nil || delta < 0 {
		return false
	}
	prevNow := p.now()
	target := p.clock + delta
	fired := false
	for p.ctx.Err() == nil {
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
			fired = true
		}
	}
	p.clock = target
	prevDetail, prevActive := p.state.detail, p.state.activeRunDetail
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
	return fired || p.state.detail != prevDetail || p.state.activeRunDetail != prevActive || p.clockDisplayChanged(prevNow, p.now())
}

func relativeAgeBucket(now, ts time.Time) int64 {
	if ts.IsZero() {
		return -1
	}
	diff := max(0, now.Sub(ts))
	switch {
	case diff < time.Minute:
		return 0
	case diff < time.Hour:
		return 1 + int64(diff/time.Minute)
	case diff < 24*time.Hour:
		return 100 + int64(diff/time.Hour)
	default:
		return 200 + int64(diff/(24*time.Hour))
	}
}

func (p *previewSession) clockDisplayChanged(prevNow, nextNow time.Time) bool {
	if p.state == nil || !nextNow.After(prevNow) {
		return false
	}
	if !p.state.nodes.copiedUntil.IsZero() && prevNow.Before(p.state.nodes.copiedUntil) && !nextNow.Before(p.state.nodes.copiedUntil) {
		return true
	}
	for _, node := range p.state.nodes.snapshots {
		if node.Record.LastSeenAt == nil {
			continue
		}
		visible := !node.Online || (p.state.nodes.configOpen && node.Record.NodeID == p.state.nodes.configNodeID)
		if visible && relativeAgeBucket(prevNow, *node.Record.LastSeenAt) != relativeAgeBucket(nextNow, *node.Record.LastSeenAt) {
			return true
		}
	}
	if p.state.selected == "services" {
		for _, preset := range p.state.activeRecentServices() {
			if ts, ok := parseUIMemoryTimestamp(preset.LastStartedAt); ok && relativeAgeBucket(prevNow, ts) != relativeAgeBucket(nextNow, ts) {
				return true
			}
		}
	}
	return false
}

func (p *previewSession) runClock() {
	scale, interval := previewClockScale(), 100*time.Millisecond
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
			mygo.RunOnMain(func() {
				if p.ctx.Err() != nil || !now.After(p.lastTick) {
					return
				}
				elapsed := now.Sub(p.lastTick)
				if scale > 1.0 {
					elapsed = time.Duration(float64(elapsed) * scale)
				}
				changed := p.advance(elapsed)
				p.lastTick = now
				if changed && p.win != nil {
					p.win.Invalidate()
				}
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

func (p *previewSession) timestamp() string { return p.now().Format(time.RFC3339Nano) }

func (p *previewSession) takeFailure() bool {
	fail := p.failNext
	p.failNext = false
	return fail
}
