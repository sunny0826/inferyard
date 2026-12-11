package catalogue

import (
	"errors"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/scoring"
)

func TestCatalogueMethodsMetricsAndComponents(t *testing.T) {
	methods, err := Methods()
	if err != nil {
		t.Fatalf("Methods() failed: %v", err)
	}
	items, ok := methods["items"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("Methods() missing non-empty items: %#v", methods)
	}
	if _, err := canonicaljson.MarshalCompact(methods); err != nil {
		t.Fatalf("Methods() canonical marshal failed: %v", err)
	}

	metrics, err := Metrics()
	if err != nil {
		t.Fatalf("Metrics() failed: %v", err)
	}
	metricItems, ok := metrics["items"].([]any)
	if !ok || len(metricItems) == 0 {
		t.Fatalf("Metrics() missing non-empty items: %#v", metrics)
	}
	if _, err := canonicaljson.MarshalCompact(metrics); err != nil {
		t.Fatalf("Metrics() canonical marshal failed: %v", err)
	}

	components := Components()
	if len(components) == 0 {
		t.Fatal("Components() returned empty map")
	}
	if _, err := canonicaljson.MarshalCompact(components); err != nil {
		t.Fatalf("Components() canonical marshal failed: %v", err)
	}
}

func TestByKindAndValidationNegatives(t *testing.T) {
	for _, kind := range []string{"methods", "metrics", "components"} {
		doc, err := ByKind(kind)
		if err != nil || doc == nil {
			t.Fatalf("ByKind(%q) = (%v, %v)", kind, doc != nil, err)
		}
	}

	_, err := ByKind("bogus")
	var ce *ContractError
	if !errors.As(err, &ce) || ce.Field != "catalogue.kind" {
		t.Fatalf("ByKind(bogus) = %v, want catalogue.kind ContractError", err)
	}

	// Duplicate method_id rejected
	dupMethods := map[string]any{
		"items": []any{
			map[string]any{"method_id": "m-1"},
			map[string]any{"method_id": "m-1"},
		},
	}
	if err := validateMethodsDoc(dupMethods); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "duplicate method") {
		t.Fatalf("validateMethodsDoc(dup) = %v, want duplicate method error", err)
	}

	// Metric definition validation negatives
	validMetric := func() map[string]any {
		return map[string]any{
			"schema_version":        scoring.SchemaVersion,
			"metric_id":             "R01",
			"name":                  "Completion Rate",
			"definition_version":    "phase2.v1",
			"unit":                  "ratio",
			"layer":                 "experiment",
			"source":                "request_ledger",
			"window":                "frozen",
			"applicability":         "terminal",
			"required_capabilities": []any{"request_ledger"},
			"aggregation":           "C/D",
			"comparison_policy":     "same",
			"implementation_status": "implemented",
			"scope":                 "core",
			"evidence_refs":         []any{},
		}
	}
	if err := validateMetricDefinition(validMetric()); err != nil {
		t.Fatalf("validMetric failed: %v", err)
	}

	verifiedNoEv := validMetric()
	verifiedNoEv["implementation_status"] = "verified"
	if err := validateMetricDefinition(verifiedNoEv); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "verification requires evidence") {
		t.Fatalf("verified without evidence = %v", err)
	}

	dupCaps := validMetric()
	dupCaps["required_capabilities"] = []any{"cap_a", "cap_a"}
	if err := validateMetricDefinition(dupCaps); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "duplicate identifier") {
		t.Fatalf("duplicate required_capabilities = %v", err)
	}

	badRefPath := validMetric()
	badRefPath["evidence_refs"] = []any{
		map[string]any{"path": "../escape.json", "sha256": strings.Repeat("a", 64)},
	}
	if err := validateMetricDefinition(badRefPath); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "relative contained artifact path") {
		t.Fatalf("escaping evidence_ref path = %v", err)
	}

	goodRef := validMetric()
	goodRef["implementation_status"] = "verified"
	goodRef["evidence_refs"] = []any{
		map[string]any{
			"path":   "evidence/run.json",
			"sha256": strings.Repeat("a", 64),
			"member": map[string]any{"kind": "input", "name": "run", "sha256": strings.Repeat("b", 64)},
		},
	}
	if err := validateMetricDefinition(goodRef); err != nil {
		t.Fatalf("verified metric with valid evidence_ref failed: %v", err)
	}
}
