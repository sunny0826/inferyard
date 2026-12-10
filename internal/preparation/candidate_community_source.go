package preparation

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"inferyard/internal/config"
	"inferyard/internal/provisioning"
)

var (
	candSHA256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	candBudgetKeys  = []string{"total_seconds", "read_seconds", "cleanup_seconds", "max_bytes"}
)

func candValidateLegacyBudget(raw any) (int64, bool) {
	m, ok := raw.(map[string]any)
	if !ok || !hasExactKeys(m, candBudgetKeys) {
		return 0, false
	}
	for _, key := range []string{"total_seconds", "read_seconds", "cleanup_seconds"} {
		switch v := m[key].(type) {
		case int:
			if v <= 0 {
				return 0, false
			}
		case int64:
			if v <= 0 {
				return 0, false
			}
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
				return 0, false
			}
		case json.Number:
			f, err := strconv.ParseFloat(string(v), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
				return 0, false
			}
		default:
			return 0, false
		}
	}
	maxBytes, ok := strictInt(m["max_bytes"])
	if !ok || maxBytes <= 0 || maxBytes > 20*(1<<30) {
		return 0, false
	}
	return maxBytes, true
}

func candQuoteURLPath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func candSourceDeclaration(recordPath string, model config.FileIdentity, repo, revision string) (string, string, error) {
	if recordPath == "" {
		if repo == "" {
			repo = "local"
		}
		return repo, revision, nil
	}
	fail := func() (string, string, error) {
		return "", "", provisioning.NewPrepError("model_source_metadata_mismatch", 2, nil)
	}
	parsed, err := readStrictJSON(recordPath, "model_source_metadata_mismatch")
	if err != nil {
		return fail()
	}
	rec, ok := parsed.(map[string]any)
	if !ok || rec == nil {
		return fail()
	}
	expected := []string{
		"definition", "parser", "platform", "repository", "revision",
		"path", "bytes", "sha256", "retrieved_at",
	}
	def := strVal(rec["definition"])
	switch def {
	case provisioning.ModelSourceDefinitionV1:
		expected = append(expected, "metadata_sha256")
	case provisioning.ModelSourceDefinitionV2:
		expected = append(expected, "metadata_sha256", "acquisition_budget")
		maxBytes, okB := candValidateLegacyBudget(rec["acquisition_budget"])
		sz, okSz := strictInt(rec["bytes"])
		if !okB || !okSz || sz > maxBytes {
			return fail()
		}
	case provisioning.ModelSourceDefinitionV3:
	default:
		return fail()
	}
	if !hasExactKeys(rec, expected) || strVal(rec["parser"]) != provisioning.ModelSourceParser {
		return fail()
	}
	host := ""
	switch strVal(rec["platform"]) {
	case "huggingface":
		host = "huggingface.co"
	case "modelscope":
		host = "modelscope.cn"
	default:
		return fail()
	}
	srcURL := "https://" + host + "/" + strVal(rec["repository"]) + "/blob/" +
		strVal(rec["revision"]) + "/" + candQuoteURLPath(strVal(rec["path"]))
	source, err := provisioning.ParseSource(srcURL)
	if err != nil || source.Revision != strVal(rec["revision"]) {
		return fail()
	}
	if def != provisioning.ModelSourceDefinitionV3 && !candSHA256HexRe.MatchString(strVal(rec["metadata_sha256"])) {
		return fail()
	}
	recBytes, okBytes := strictInt(rec["bytes"])
	recSHA := strVal(rec["sha256"])
	if !okBytes || recBytes != model.Size || !candSHA256HexRe.MatchString(recSHA) ||
		(model.SHA256 != "" && recSHA != model.SHA256) || !model.Unchanged() {
		return fail()
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", strVal(rec["retrieved_at"])); err != nil {
		return fail()
	}
	if (repo != "" && repo != source.Repository) || (revision != "" && revision != source.Revision) {
		return fail()
	}
	return source.Repository, source.Revision, nil
}
