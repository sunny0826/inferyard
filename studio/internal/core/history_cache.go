package core

import (
	"inferyard/studio/internal/evidence"
	"os"
	"path/filepath"
)

type fileStatSig struct {
	exists  bool
	regular bool
	size    int64
	modTime int64
}

type cachedRunScan struct {
	batchPath         string
	inputsSig         fileStatSig
	manifestSig       fileStatSig
	eventsSig         fileStatSig
	isContextSpeed    bool
	id                string
	path              string
	sealed            bool
	trialID           string
	relation          string
	parentRunID       string
	planTrialIDs      []string
	baseSummary       RunSummary
	resumableByEvents bool
}

func lstatSig(path string) (fileStatSig, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return fileStatSig{}, nil
	}
	if err != nil {
		return fileStatSig{}, err
	}
	return fileStatSig{
		exists:  true,
		regular: info.Mode().IsRegular(),
		size:    info.Size(),
		modTime: info.ModTime().UnixNano(),
	}, nil
}

func readHostDirtyRunID(path string) (string, error) {
	return evidence.ReadDirtyRunID(path)
}

func (s *Service) scanRunCached(dir, batch string) (cachedRunScan, bool) {
	inSig, inErr := lstatSig(filepath.Join(dir, "inputs.json"))
	if inErr != nil || !inSig.exists || !inSig.regular {
		return cachedRunScan{}, false
	}
	manSig, manErr := lstatSig(filepath.Join(dir, "manifest.json"))
	if manErr != nil || (manSig.exists && !manSig.regular) {
		return cachedRunScan{}, false
	}
	evSig, evErr := lstatSig(filepath.Join(dir, "events.jsonl"))
	if evErr != nil || (evSig.exists && !evSig.regular) {
		return cachedRunScan{}, false
	}

	s.caches.mu.Lock()
	if entry, ok := s.caches.runs[dir]; ok &&
		entry.batchPath == batch &&
		entry.inputsSig == inSig &&
		entry.manifestSig == manSig &&
		entry.eventsSig == evSig {
		copied := entry
		copied.baseSummary = clone(entry.baseSummary)
		s.caches.mu.Unlock()
		return copied, true
	}
	s.caches.mu.Unlock()

	r, err := evidence.ReadRun(dir, batch)
	if err != nil {
		return cachedRunScan{}, false
	}
	if evidence.IsContextSpeedRun(r.Inputs) {
		entry := cachedRunScan{
			batchPath:      batch,
			inputsSig:      inSig,
			manifestSig:    manSig,
			eventsSig:      evSig,
			isContextSpeed: true,
			id:             r.ID,
			path:           dir,
		}
		s.storeCachedRunScan(dir, entry)
		return entry, true
	}

	a := newAggregate(r.Inputs)
	rows, _, tailErr := evidence.Tail(filepath.Join(r.Path, "events.jsonl"), evidence.Cursor{})
	if tailErr != nil && !os.IsNotExist(tailErr) {
		return cachedRunScan{}, false
	}
	a.events(rows)

	resumableByEvents := a.Progress.Total != nil && a.Progress.Done < *a.Progress.Total
	if !resumableByEvents {
		durationStarted, durationComplete := false, false
		for _, rec := range rows {
			if rec.EventType == "duration_started" {
				durationStarted = true
			}
			if rec.EventType == "duration_closed" {
				durationComplete = str(text(obj(document(rec.Raw)["data"])["reason"])) == "duration_elapsed"
			}
		}
		resumableByEvents = durationStarted && !durationComplete
	}

	doc := document(r.Inputs)
	docs := obj(doc["documents"])
	runDoc := obj(obj(docs["run"])["payload"])
	configDoc := obj(obj(docs["config"])["payload"])
	bundleDoc := obj(obj(docs["bundle"])["payload"])
	planDoc := obj(obj(docs["plan"])["payload"])

	var planTrials []string
	if rawTrials, ok := planDoc["trials"].([]any); ok {
		planTrials = make([]string, 0, len(rawTrials))
		for _, tr := range rawTrials {
			planTrials = append(planTrials, str(text(obj(tr)["trial_id"])))
		}
	}

	categories := caseCategories(r.Inputs)
	v := RunSummary{
		RunId:        r.ID,
		Path:         r.Path,
		Status:       "partial",
		Sealed:       r.State == evidence.Sealed,
		StopReason:   a.stop,
		StartedAt:    a.started,
		FinishedAt:   a.finished,
		Relation:     text(runDoc["relation"]),
		ParentRunId:  text(runDoc["parent_run_id"]),
		ModelName:    text(obj(configDoc["model"])["display_name"]),
		ModelPath:    text(obj(configDoc["model"])["local_path"]),
		Engine:       text(obj(configDoc["engine"])["adapter"]),
		EngineFamily: text(obj(configDoc["engine"])["family"]),
		Backend:      text(obj(configDoc["engine"])["backend"]),
		ServedModel:  text(obj(configDoc["engine"])["served_model"]),
		Bundle:       text(bundleDoc["bundle_id"]),
	}
	if r.BatchPath != "" {
		v.BatchId = ptr(filepath.Base(r.BatchPath))
	}
	if a.stop != nil {
		v.Completeness = ptr("incomplete")
		if runComplete(a.Progress, r, runDoc, a.stop) {
			v.Completeness = ptr("complete")
		}
	}
	if score, ok := runScore(a.Progress.Cases, categories, str(v.Completeness) == "complete"); ok {
		v.Score = &score
	}

	entry := cachedRunScan{
		batchPath:         batch,
		inputsSig:         inSig,
		manifestSig:       manSig,
		eventsSig:         evSig,
		id:                r.ID,
		path:              r.Path,
		sealed:            v.Sealed,
		trialID:           str(text(runDoc["trial_id"])),
		relation:          str(text(runDoc["relation"])),
		parentRunID:       str(text(runDoc["parent_run_id"])),
		planTrialIDs:      planTrials,
		baseSummary:       clone(v),
		resumableByEvents: resumableByEvents,
	}
	s.storeCachedRunScan(dir, entry)
	return entry, true
}

func (s *Service) storeCachedRunScan(dir string, entry cachedRunScan) {
	s.caches.mu.Lock()
	defer s.caches.mu.Unlock()
	if s.caches.runs == nil {
		s.caches.runs = map[string]cachedRunScan{}
	}
	if len(s.caches.runs) >= 2048 {
		clear(s.caches.runs)
	}
	copied := entry
	copied.baseSummary = clone(entry.baseSummary)
	s.caches.runs[dir] = copied
}
