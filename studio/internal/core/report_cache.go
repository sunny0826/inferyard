package core

import (
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type serviceCaches struct {
	mu           sync.Mutex
	reports      map[string]cachedStudioReport
	runInputs    map[string]cachedRunInputs
	speedResults map[string]cachedSpeedResult
	candidates   map[string]cachedCandidateDesc
	runs         map[string]cachedRunScan
	progress     *cachedProgressEntry
}

func (c *serviceCaches) clearAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reports = nil
	c.runInputs = nil
	c.speedResults = nil
	c.candidates = nil
	c.runs = nil
	c.progress = nil
}

func (s *Service) evictProgressCache() {
	s.caches.mu.Lock()
	s.caches.progress = nil
	s.caches.mu.Unlock()
}

type cachedStudioReport struct {
	size    int64
	modTime int64
	report  inferyard.StudioReport
}

type cachedRunInputs struct {
	size         int64
	modTime      int64
	engineFamily string
	modelPath    string
	contextSize  int64
}

type cachedSpeedResult struct {
	size    int64
	modTime int64
	cliPath string
	planSHA string
	result  inferyard.ContextSpeedResult
}

type cachedCandidateDesc struct {
	size        int64
	modTime     int64
	cliKey      string
	installsKey string
	enginePath  string
	engineSize  int64
	engineMTime int64
	modelPath   string
	modelSize   int64
	modelMTime  int64
	desc        inferyard.CandidateDescription
}

func reportCacheKey(p string) string {
	if resolved, err := canonical(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

func (s *Service) loadStudioReport(studioJSONPath string) (inferyard.StudioReport, os.FileInfo, error) {
	cleanPath := reportCacheKey(studioJSONPath)
	st, err := os.Stat(cleanPath)
	if err != nil {
		s.evictStudioReportCache(cleanPath)
		return inferyard.StudioReport{}, nil, err
	}
	if !st.Mode().IsRegular() {
		s.evictStudioReportCache(cleanPath)
		return inferyard.StudioReport{}, nil, os.ErrInvalid
	}
	size, modTime := st.Size(), st.ModTime().UnixNano()
	s.caches.mu.Lock()
	if entry, ok := s.caches.reports[cleanPath]; ok && entry.size == size && entry.modTime == modTime {
		copied := clone(entry.report)
		s.caches.mu.Unlock()
		return copied, st, nil
	}
	s.caches.mu.Unlock()

	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		s.evictStudioReportCache(cleanPath)
		return inferyard.StudioReport{}, st, err
	}
	report, err := inferyard.ParseStudioReport(raw)
	if err != nil {
		s.evictStudioReportCache(cleanPath)
		return inferyard.StudioReport{}, st, err
	}
	s.enrichStudioReportFromInputs(&report, filepath.Dir(cleanPath))
	s.caches.mu.Lock()
	if s.caches.reports == nil {
		s.caches.reports = map[string]cachedStudioReport{}
	}
	if len(s.caches.reports) >= 512 {
		clear(s.caches.reports)
	}
	s.caches.reports[cleanPath] = cachedStudioReport{
		size:    size,
		modTime: modTime,
		report:  clone(report),
	}
	s.caches.mu.Unlock()
	return report, st, nil
}

func (s *Service) evictStudioReportCache(cleanPath string) {
	key := reportCacheKey(cleanPath)
	s.caches.mu.Lock()
	delete(s.caches.reports, key)
	s.caches.mu.Unlock()
}

func (s *Service) CachedReportIndex(reference string) (*ReportIndex, bool) {
	path, e := s.resolveReportStudioJSON(reference)
	if e != nil {
		return nil, false
	}
	cleanPath := reportCacheKey(path)
	st, err := os.Stat(cleanPath)
	if err != nil || !st.Mode().IsRegular() {
		return nil, false
	}
	s.caches.mu.Lock()
	entry, ok := s.caches.reports[cleanPath]
	if !ok || entry.size != st.Size() || entry.modTime != st.ModTime().UnixNano() {
		s.caches.mu.Unlock()
		return nil, false
	}
	copied := clone(entry.report)
	s.caches.mu.Unlock()
	return &copied, true
}

func (s *Service) enrichStudioReportFromInputs(report *inferyard.StudioReport, reportDir string) {
	if report == nil {
		return
	}
	for i := range report.Runs {
		run := &report.Runs[i]
		needFamily := run.Profile.Engine.Family == nil || strings.TrimSpace(*run.Profile.Engine.Family) == ""
		needContext := run.ContextSize == nil
		if !needFamily && !needContext {
			continue
		}
		fam, _, ctxSize := s.readRunInputsConfigCached(run.Source.Path, reportDir)
		if needFamily && fam != "" {
			run.Profile.Engine.Family = ptr(fam)
		}
		if needContext && ctxSize > 0 {
			run.ContextSize = ptr(ctxSize)
		}
	}
}

func (s *Service) readRunInputsConfigCached(sourcePath, reportDir string) (engineFamily, modelPath string, contextSize int64) {
	p := strings.TrimSpace(sourcePath)
	if p == "" {
		return "", "", 0
	}
	if !filepath.IsAbs(p) && reportDir != "" {
		p = filepath.Join(reportDir, p)
	}
	inputsPath := filepath.Clean(filepath.Join(p, "inputs.json"))
	st, err := os.Stat(inputsPath)
	if err != nil || !st.Mode().IsRegular() {
		return "", "", 0
	}
	size, modTime := st.Size(), st.ModTime().UnixNano()
	s.caches.mu.Lock()
	if entry, ok := s.caches.runInputs[inputsPath]; ok && entry.size == size && entry.modTime == modTime {
		s.caches.mu.Unlock()
		return entry.engineFamily, entry.modelPath, entry.contextSize
	}
	s.caches.mu.Unlock()

	fam, mp, ctxSize := readRunInputsConfig(sourcePath, reportDir)
	s.caches.mu.Lock()
	if s.caches.runInputs == nil {
		s.caches.runInputs = map[string]cachedRunInputs{}
	}
	if len(s.caches.runInputs) >= 1024 {
		clear(s.caches.runInputs)
	}
	s.caches.runInputs[inputsPath] = cachedRunInputs{
		size:         size,
		modTime:      modTime,
		engineFamily: fam,
		modelPath:    mp,
		contextSize:  ctxSize,
	}
	s.caches.mu.Unlock()
	return fam, mp, ctxSize
}

func (s *Service) cachedSpeedResultGet(batchPath, cliPath, planSHA string) (inferyard.ContextSpeedResult, bool) {
	st, err := os.Stat(filepath.Join(batchPath, "batch.json"))
	if err != nil || !st.Mode().IsRegular() {
		return inferyard.ContextSpeedResult{}, false
	}
	s.caches.mu.Lock()
	defer s.caches.mu.Unlock()
	entry, ok := s.caches.speedResults[batchPath]
	if !ok || entry.size != st.Size() || entry.modTime != st.ModTime().UnixNano() || entry.cliPath != cliPath || entry.planSHA != planSHA {
		return inferyard.ContextSpeedResult{}, false
	}
	return clone(entry.result), true
}

func (s *Service) cachedSpeedResultPut(batchPath, cliPath, planSHA string, result inferyard.ContextSpeedResult) {
	st, err := os.Stat(filepath.Join(batchPath, "batch.json"))
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	s.caches.mu.Lock()
	defer s.caches.mu.Unlock()
	if s.caches.speedResults == nil {
		s.caches.speedResults = map[string]cachedSpeedResult{}
	}
	if len(s.caches.speedResults) >= 256 {
		clear(s.caches.speedResults)
	}
	s.caches.speedResults[batchPath] = cachedSpeedResult{
		size:    st.Size(),
		modTime: st.ModTime().UnixNano(),
		cliPath: cliPath,
		planSHA: planSHA,
		result:  clone(result),
	}
}
