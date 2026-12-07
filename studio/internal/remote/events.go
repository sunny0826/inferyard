package remote

import (
	"sync"
	"time"
)

const eventBusBufferSize = 64

type eventSubscriber struct {
	ch           chan HubEvent
	overflowSent bool
}

type eventBus struct {
	mu          sync.Mutex
	nextID      uint64
	subscribers map[uint64]*eventSubscriber
	closed      bool
}

func isNoisyProgressEvent(event HubEvent) bool {
	return event.Type == HubEventPeerEvent && event.EventName == EventJobProgress
}

func (b *eventBus) subscribe() (<-chan HubEvent, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		ch := make(chan HubEvent)
		close(ch)
		return ch, func() {}
	}
	b.nextID++
	id := b.nextID
	sub := &eventSubscriber{ch: make(chan HubEvent, eventBusBufferSize)}
	if b.subscribers == nil {
		b.subscribers = make(map[uint64]*eventSubscriber)
	}
	b.subscribers[id] = sub
	var once sync.Once
	return sub.ch, func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if existing, ok := b.subscribers[id]; ok {
				delete(b.subscribers, id)
				close(existing.ch)
			}
		})
	}
}

func (b *eventBus) emit(event HubEvent) {
	event.Timestamp = time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	noisy := isNoisyProgressEvent(event)
	for _, sub := range b.subscribers {
		capN := cap(sub.ch)
		if noisy {
			if len(sub.ch) >= capN/2 {
				continue
			}
			select {
			case sub.ch <- event:
			default:
			}
			continue
		}
		if len(sub.ch) < capN-1 {
			sub.ch <- event
			sub.overflowSent = false
			continue
		}
		if !sub.overflowSent {
			sentinel := HubEvent{
				Type:      HubEventResyncRequired,
				Reason:    "event_buffer_overflow",
				Timestamp: event.Timestamp,
			}
			select {
			case sub.ch <- sentinel:
				sub.overflowSent = true
			default:
			}
		}
	}
}

func (b *eventBus) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, sub := range b.subscribers {
		delete(b.subscribers, id)
		close(sub.ch)
	}
}
