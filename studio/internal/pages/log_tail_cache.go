package pages

import "time"

const (
	logTailRefreshInterval = 750 * time.Millisecond
	logTailCacheLimit      = 32
)

type logTailEntry struct {
	text      string
	err       error
	loaded    bool
	loading   bool
	fetchedAt time.Time
}

type logTailCache struct {
	entries map[string]logTailEntry
}

func (s *viewState) cachedLogTail(key string, read func() (string, error)) (string, error, bool) {
	if key == "" || read == nil {
		return "", nil, true
	}
	now := time.Now()
	entry := s.logTails.entries[key]
	if entry.loaded && now.Sub(entry.fetchedAt) < logTailRefreshInterval {
		return entry.text, entry.err, true
	}
	if entry.loading {
		return entry.text, entry.err, entry.loaded
	}
	if s.win == nil && s.updateWindow == nil {
		tail, err := read()
		s.storeLogTail(key, tail, err, now)
		return tail, err, true
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		return entry.text, entry.err, entry.loaded
	}
	entry.loading = true
	s.setLogTailEntry(key, entry)
	go func() {
		tail, err := read()
		s.updateViewIfActive(func() {
			s.storeLogTail(key, tail, err, time.Now())
		})
	}()
	return entry.text, entry.err, entry.loaded
}

func (s *viewState) storeLogTail(key, text string, err error, at time.Time) {
	s.setLogTailEntry(key, logTailEntry{
		text:      text,
		err:       err,
		loaded:    true,
		loading:   false,
		fetchedAt: at,
	})
}

func (s *viewState) setLogTailEntry(key string, entry logTailEntry) {
	if s.logTails.entries == nil {
		s.logTails.entries = map[string]logTailEntry{}
	}
	if _, exists := s.logTails.entries[key]; !exists && len(s.logTails.entries) >= logTailCacheLimit {
		var oldestKey string
		var oldestAt time.Time
		for k, v := range s.logTails.entries {
			if v.loading {
				continue
			}
			if oldestKey == "" || v.fetchedAt.Before(oldestAt) {
				oldestKey, oldestAt = k, v.fetchedAt
			}
		}
		if oldestKey != "" {
			delete(s.logTails.entries, oldestKey)
		}
	}
	s.logTails.entries[key] = entry
}
