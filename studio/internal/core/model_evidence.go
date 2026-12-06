package core

import (
	"cmp"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type EngineSpeedRecord struct {
	Engine          string   `json:"engine"`
	TokensPerSecond float64  `json:"tokens_per_second"`
	TTFTMs          *float64 `json:"ttft_ms,omitempty"`
	ReportRef       string   `json:"report_ref"`
	Exclusivity     string   `json:"exclusivity,omitempty"`
	CreatedAt       string   `json:"created_at,omitempty"`
}

type ModelEvidenceSummary struct {
	Model    string              `json:"model"`
	Best     *EngineSpeedRecord  `json:"best,omitempty"`
	ByEngine []EngineSpeedRecord `json:"by_engine,omitempty"`
}

type modelEvidenceBucket struct {
	displayName string
	byEngine    map[string]EngineSpeedRecord
}

func recordModelEvidence(buckets map[string]*modelEvidenceBucket, modelKey, displayName, engineKey string, rec EngineSpeedRecord) {
	bucket, ok := buckets[modelKey]
	if !ok {
		bucket = &modelEvidenceBucket{displayName: displayName, byEngine: map[string]EngineSpeedRecord{}}
		buckets[modelKey] = bucket
	}
	existing, exists := bucket.byEngine[engineKey]
	if !exists || rec.TokensPerSecond > existing.TokensPerSecond ||
		(rec.TokensPerSecond == existing.TokensPerSecond && rec.CreatedAt > existing.CreatedAt) {
		bucket.byEngine[engineKey] = rec
	}
}

func finalizeModelEvidenceBuckets(buckets map[string]*modelEvidenceBucket) map[string]ModelEvidenceSummary {
	out := make(map[string]ModelEvidenceSummary, len(buckets))
	for modelKey, bucket := range buckets {
		if len(bucket.byEngine) == 0 {
			continue
		}
		records := make([]EngineSpeedRecord, 0, len(bucket.byEngine))
		for _, rec := range bucket.byEngine {
			records = append(records, rec)
		}
		sort.SliceStable(records, func(i, j int) bool {
			if records[i].TokensPerSecond != records[j].TokensPerSecond {
				return records[i].TokensPerSecond > records[j].TokensPerSecond
			}
			return records[i].Engine < records[j].Engine
		})
		best := records[0]
		out[modelKey] = ModelEvidenceSummary{Model: bucket.displayName, Best: &best, ByEngine: records}
	}
	return out
}

func NormalizeModelEvidenceKey(model string) string {
	s := strings.TrimSpace(model)
	if s == "" {
		return ""
	}
	if filepath.IsAbs(s) || strings.HasPrefix(s, "~/") {
		s = filepath.Base(s)
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.ToLower(s), ".gguf"))
}

func NormalizeEvidenceEngineKey(raw string) string { key, _ := normalizeEvidenceEngine(raw); return key }

var evidenceEngineRules = []struct {
	key, display                 string
	tokens, binaryOnly, textOnly []string
}{
	{"polystrata", "PolyStrata", []string{"polystrata", "strata-poly"}, nil, nil},
	{"strata", "Strata", []string{"strata-q4-lite", "strata-v"}, []string{"/strata/"}, nil},
	{"ninfer", "NInfer", []string{"ninfer"}, nil, nil},
	{"kvmem", "KVMem", []string{"kvmem"}, nil, nil},
	{"llama.cpp", "llama.cpp", []string{"llama-server", "llama.cpp", "llama-cpp"}, nil, []string{"llama_cpp", "prism_llama_server_v1", "llama_cpp_b11146_v1", "llama"}},
	{"mlx-lm", "mlx-lm", []string{"mlx_lm", "mlx-lm"}, nil, []string{"mlx"}},
	{"vllm", "vLLM", []string{"vllm"}, nil, nil},
	{"lmstudio", "LM Studio", []string{"lmstudio", "lm-studio"}, nil, []string{"lm studio"}},
	{"ollama", "Ollama", []string{"ollama"}, nil, nil},
}

func matchEvidenceEngine(lower string, binaryPath bool) (string, string, bool) {
	if !binaryPath && lower == "strata" {
		return "strata", "Strata", true
	}
	for _, r := range evidenceEngineRules {
		if containsAnySub(lower, r.tokens...) || (binaryPath && containsAnySub(lower, r.binaryOnly...)) || (!binaryPath && containsAnySub(lower, r.textOnly...)) {
			return r.key, r.display, true
		}
	}
	return "", "", false
}

func normalizeEvidenceEngine(raw string) (key, display string) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if s == "" || lower == "local_openai_v1" {
		return "", ""
	}
	if k, d, ok := matchEvidenceEngine(lower, false); ok {
		return k, d
	}
	return lower, s
}

func engineFromReportProfile(eng ReportEngine) (key, display string) {
	if eng.Family != nil && strings.TrimSpace(*eng.Family) != "" {
		if k, d := normalizeEvidenceEngine(*eng.Family); k != "" {
			return k, d
		}
	}
	if eng.BinaryPath != nil && strings.TrimSpace(*eng.BinaryPath) != "" {
		trimmed := strings.TrimSpace(*eng.BinaryPath)
		if k, d, ok := matchEvidenceEngine(strings.ToLower(trimmed), true); ok {
			return k, d
		}
		if base := filepath.Base(strings.ReplaceAll(trimmed, "\\", "/")); base != "" && base != "." && base != "/" {
			return strings.ToLower(base), base
		}
	}
	return normalizeEvidenceEngine(eng.Adapter)
}

func ReportEngineDisplay(eng ReportEngine) string { _, d := engineFromReportProfile(eng); return d }

func (s *Service) ModelBenchmarkEvidence() map[string]ModelEvidenceSummary {
	_, summaries, apiErr := s.Reports()
	if apiErr != nil || len(summaries) == 0 {
		return map[string]ModelEvidenceSummary{}
	}
	history, _ := s.History()
	return s.ModelBenchmarkEvidenceWith(summaries, history)
}

func (s *Service) ModelBenchmarkEvidenceWith(summaries []ReportSummary, history RunHistoryResponse) map[string]ModelEvidenceSummary {
	if len(summaries) == 0 {
		return map[string]ModelEvidenceSummary{}
	}
	return s.modelBenchmarkEvidenceFromData(summaries, history, s.registry())
}

func (s *Service) modelBenchmarkEvidenceFromData(summaries []ReportSummary, history RunHistoryResponse, reg registryData) map[string]ModelEvidenceSummary {
	if len(summaries) == 0 {
		return map[string]ModelEvidenceSummary{}
	}
	runAliases, regAliases := buildRunModelKeyAliasesFromHistory(history), buildRegistryModelKeyAliases(reg)
	exclPath := s.exclusivityFilePath()
	s.exclusivityMu.Lock()
	exclStore := readExclusivityStore(exclPath)
	s.exclusivityMu.Unlock()

	buckets := map[string]*modelEvidenceBucket{}
	for _, summary := range summaries {
		if summary.Unreadable || summary.ReportId == "" {
			continue
		}
		report, err := s.ReportIndex(summary.ReportId)
		if err != nil || report == nil {
			continue
		}
		createdAt := str(summary.ModifiedAt)
		for _, run := range report.Runs {
			if run.Dashboard.Throughput == nil || run.Dashboard.Throughput.OutputTokensPerSecond == nil {
				continue
			}
			tps := *run.Dashboard.Throughput.OutputTokensPerSecond
			if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
				continue
			}
			inputsEngineFamily, inputsModelPath, _ := s.readRunInputsConfigCached(run.Source.Path, summary.Path)
			modelKeys := collectRunModelKeys(run, inputsModelPath, runAliases, regAliases)
			if len(modelKeys) == 0 {
				continue
			}
			var engineKey, engineDisplay string
			if inputsEngineFamily != "" {
				engineKey, engineDisplay = normalizeEvidenceEngine(inputsEngineFamily)
			}
			if engineKey == "" {
				engineKey, engineDisplay = engineFromReportProfile(run.Profile.Engine)
			}
			if engineKey == "" {
				continue
			}
			rec := EngineSpeedRecord{
				Engine: engineDisplay, TokensPerSecond: tps, ReportRef: summary.ReportId,
				Exclusivity: exclusivityFromStore(exclStore, run.Source.RunID, summary.ReportId), CreatedAt: createdAt,
			}
			modelDisplay := strings.TrimSpace(run.Model)
			for _, modelKey := range modelKeys {
				recordModelEvidence(buckets, modelKey, modelDisplay, engineKey, rec)
			}
		}
	}
	return finalizeModelEvidenceBuckets(buckets)
}

func exclusivityFromStore(store exclusivityStore, runID, reportRef string) string {
	if runID != "" {
		if st, ok := store.Runs[runID]; ok && validExclusivityStatus(st) {
			return st
		}
	}
	if reportRef != "" {
		if st, ok := store.Reports[reportRef]; ok && validExclusivityStatus(st) {
			return st
		}
	}
	return ExclusivityUnknown
}

func buildRunModelKeyAliasesFromHistory(history RunHistoryResponse) map[string][]string {
	aliases := map[string][]string{}
	addRun := func(r RunSummary) {
		if r.RunId == "" {
			return
		}
		var keys []string
		for _, raw := range []string{str(r.ModelName), str(r.ModelPath)} {
			if k := NormalizeModelEvidenceKey(raw); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			aliases[r.RunId] = keys
		}
	}
	for _, b := range history.Batches {
		for _, r := range b.Runs {
			addRun(r)
		}
	}
	for _, r := range history.StandaloneRuns {
		addRun(r)
	}
	return aliases
}

func buildRegistryModelKeyAliases(reg registryData) map[string][]string {
	aliases := map[string][]string{}
	for _, entry := range reg.models {
		rawNames := []string{entry.model.Name, entry.displayName}
		if entry.path != "" {
			rawNames = append(rawNames, filepath.Base(entry.path))
		}
		if entry.rawPath != "" {
			rawNames = append(rawNames, filepath.Base(entry.rawPath))
		}
		seen, group := map[string]bool{}, []string{}
		for _, raw := range rawNames {
			if k := NormalizeModelEvidenceKey(raw); k != "" && !seen[k] {
				seen[k] = true
				group = append(group, k)
			}
		}
		if len(group) < 2 {
			continue
		}
		for _, k := range group {
			aliases[k] = append(aliases[k], group...)
		}
	}
	return aliases
}

func collectRunModelKeys(run ReportRun, inputsModelPath string, runAliases, regAliases map[string][]string) []string {
	seen, out := map[string]bool{}, []string{}
	add := func(k string) {
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	add(NormalizeModelEvidenceKey(run.Model))
	if run.Source.RunID != "" {
		for _, k := range runAliases[run.Source.RunID] {
			add(k)
		}
	}
	if inputsModelPath != "" {
		add(NormalizeModelEvidenceKey(filepath.Base(inputsModelPath)))
		add(NormalizeModelEvidenceKey(inputsModelPath))
	}
	for i := 0; i < len(out); i++ {
		for _, alias := range regAliases[out[i]] {
			add(alias)
		}
	}
	return out
}

func readRunInputsConfig(sourcePath, reportDir string) (engineFamily, modelPath string, contextSize int64) {
	p := strings.TrimSpace(sourcePath)
	if p == "" {
		return "", "", 0
	}
	if !filepath.IsAbs(p) && reportDir != "" {
		p = filepath.Join(reportDir, p)
	}
	raw, err := os.ReadFile(filepath.Join(p, "inputs.json"))
	if err != nil {
		return "", "", 0
	}
	if cfg := payload(raw, "config"); cfg != nil {
		engineFamily = strings.TrimSpace(str(text(obj(cfg["engine"])["family"])))
		if ctx := integer(obj(cfg["conditions"])["context_size"]); ctx != nil && *ctx > 0 {
			contextSize = *ctx
		}
		modelDoc := obj(cfg["model"])
		modelPath = cmp.Or(strings.TrimSpace(str(text(modelDoc["local_path"]))), strings.TrimSpace(str(text(modelDoc["display_name"]))))
	}
	if modelPath != "" {
		return engineFamily, modelPath, contextSize
	}
	var doc struct {
		ModelPath string `json:"model_path"`
		Model     struct {
			Path string `json:"path"`
			Name string `json:"name"`
		} `json:"model"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return engineFamily, "", contextSize
	}
	if strings.TrimSpace(doc.ModelPath) != "" {
		return engineFamily, doc.ModelPath, contextSize
	}
	if strings.TrimSpace(doc.Model.Path) != "" {
		return engineFamily, doc.Model.Path, contextSize
	}
	return engineFamily, doc.Model.Name, contextSize
}

func bestSpeedFromEvidence(ev map[string]ModelEvidenceSummary, modelKey, engine string) (*EngineSpeedRecord, bool) {
	summary, ok := ev[modelKey]
	if !ok || summary.Best == nil {
		return nil, false
	}
	engineKey, _ := normalizeEvidenceEngine(engine)
	if engineKey == "" {
		best := *summary.Best
		return &best, true
	}
	for _, rec := range summary.ByEngine {
		if recKey, _ := normalizeEvidenceEngine(rec.Engine); recKey == engineKey {
			copied := rec
			return &copied, true
		}
	}
	return nil, false
}

func (s *Service) BestSpeedFor(model, engine string) (*EngineSpeedRecord, bool) {
	if modelKey := NormalizeModelEvidenceKey(model); modelKey != "" {
		return bestSpeedFromEvidence(s.ModelBenchmarkEvidence(), modelKey, engine)
	}
	return nil, false
}

func (s *Service) BestSpeedForNode(nodeID, model, engine string) (*EngineSpeedRecord, bool) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.BestSpeedFor(model, engine)
	}
	if modelKey := normalizeRemoteModelEvidenceKey(model); validNodeID(nodeID) && modelKey != "" {
		return bestSpeedFromEvidence(s.remoteModelBenchmarkEvidence(nodeID), modelKey, engine)
	}
	return nil, false
}
