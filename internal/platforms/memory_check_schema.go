package platforms

import (
	"fmt"

	"inferyard/internal/evidence"
)

var (
	memTopKeys = map[string]bool{
		"schema_version": true, "kind": true, "platform": true, "captured_at": true,
		"collection_ns": true, "memory_total": true, "memory_available": true,
		"coverage": true, "budget": true, "protected_requests": true,
		"processes": true, "groups": true, "limitations": true,
	}
	memReadingKeys  = map[string]bool{"value": true, "source": true, "missing_reason": true}
	memReasonKeys   = map[string]bool{"code": true, "pid": true}
	memDecisionKeys = map[string]bool{"status": true, "reasons": true}
	memCoverageKeys = map[string]bool{
		"total_pids": true, "observed": true, "missing": true,
		"unobserved": true, "complete": true, "truncation_reason": true,
	}
	memBudgetKeys = map[string]bool{"deadline_seconds": true, "max_processes": true}
	memReqKeys    = map[string]bool{"pid": true, "start_identity": true, "status": true, "reason": true}
)

func memContractErr(field, reason string) error {
	return &evidence.ContractError{Field: field, Reason: reason}
}

func memCheckObjectKeys(m map[string]any, allowed map[string]bool, optional string, path string) error {
	if m == nil {
		return memContractErr(path, "expected object")
	}
	for k := range m {
		if !allowed[k] {
			return memContractErr(path+"."+k, "unexpected property")
		}
	}
	for k := range allowed {
		if k == optional {
			continue
		}
		if _, ok := m[k]; !ok {
			return memContractErr(path+"."+k, "missing required property")
		}
	}
	return nil
}

func memCheckLabel(v any, path string) error {
	s, ok := v.(string)
	if !ok || len(s) == 0 {
		return memContractErr(path, "expected non-empty string")
	}
	return nil
}

func memCheckNullableLabel(v any, path string) error {
	if v == nil {
		return nil
	}
	return memCheckLabel(v, path)
}

func memCheckNat(v any, path string) (int64, error) {
	n, ok := memStrictInt(v)
	if !ok || n < 0 {
		return 0, memContractErr(path, "expected non-negative integer")
	}
	return n, nil
}

func memCheckPos(v any, path string) (int64, error) {
	n, ok := memStrictInt(v)
	if !ok || n < 1 {
		return 0, memContractErr(path, "expected positive integer")
	}
	return n, nil
}

func memCheckNullableNat(v any, path string) error {
	if v == nil {
		return nil
	}
	_, err := memCheckNat(v, path)
	return err
}

func memCheckNullablePos(v any, path string) error {
	if v == nil {
		return nil
	}
	_, err := memCheckPos(v, path)
	return err
}

func memCheckBool(v any, path string) (bool, error) {
	b, ok := v.(bool)
	if !ok {
		return false, memContractErr(path, "expected boolean")
	}
	return b, nil
}

func memCheckReadingSchema(v any, path string) error {
	m, ok := v.(map[string]any)
	if !ok {
		return memContractErr(path, "expected object")
	}
	if err := memCheckObjectKeys(m, memReadingKeys, "", path); err != nil {
		return err
	}
	if err := memCheckNullableNat(m["value"], path+".value"); err != nil {
		return err
	}
	if err := memCheckLabel(m["source"], path+".source"); err != nil {
		return err
	}
	return memCheckNullableLabel(m["missing_reason"], path+".missing_reason")
}

func memCheckDecisionSchema(v any, path string) error {
	m, ok := v.(map[string]any)
	if !ok {
		return memContractErr(path, "expected object")
	}
	if err := memCheckObjectKeys(m, memDecisionKeys, "", path); err != nil {
		return err
	}
	st, ok := m["status"].(string)
	if !ok || (st != "protected" && st != "unknown" && st != "review") {
		return memContractErr(path+".status", "invalid decision status")
	}
	reasons, ok := memStrictMapSlice(m["reasons"])
	if !ok || len(reasons) < 1 {
		return memContractErr(path+".reasons", "expected non-empty array")
	}
	for i, r := range reasons {
		rp := fmt.Sprintf("%s.reasons[%d]", path, i)
		if err := memCheckObjectKeys(r, memReasonKeys, "", rp); err != nil {
			return err
		}
		if err := memCheckLabel(r["code"], rp+".code"); err != nil {
			return err
		}
		if err := memCheckNullableNat(r["pid"], rp+".pid"); err != nil {
			return err
		}
	}
	return nil
}

func memValidateDocumentSchema(doc map[string]any) (bool, error) {
	if err := memCheckObjectKeys(doc, memTopKeys, "", "memory_check"); err != nil {
		return false, err
	}
	ver, ok := memStrictInt(doc["schema_version"])
	if !ok || ver != evidence.SchemaVersion {
		return false, memContractErr("schema_version", "expected schema_version 3")
	}
	kind, _ := doc["kind"].(string)
	plat, _ := doc["platform"].(string)
	var windows bool
	switch {
	case kind == "memory_check.v1" && plat == "Darwin":
		windows = false
	case kind == "memory_check.windows.v1" && plat == "Windows":
		windows = true
	default:
		return false, memContractErr("kind", "invalid kind or platform")
	}
	if err := memCheckLabel(doc["captured_at"], "captured_at"); err != nil {
		return false, err
	}
	if _, err := memCheckNat(doc["collection_ns"], "collection_ns"); err != nil {
		return false, err
	}
	if err := memCheckReadingSchema(doc["memory_total"], "memory_total"); err != nil {
		return false, err
	}
	if err := memCheckReadingSchema(doc["memory_available"], "memory_available"); err != nil {
		return false, err
	}
	if err := memValidateCoverageBudgetSchema(doc); err != nil {
		return false, err
	}
	if err := memValidateRequestsAndLimitsSchema(doc); err != nil {
		return false, err
	}
	if err := memValidateProcessesSchema(doc["processes"], windows); err != nil {
		return false, err
	}
	if err := memValidateGroupsSchema(doc["groups"], windows); err != nil {
		return false, err
	}
	return windows, nil
}

func memValidateCoverageBudgetSchema(doc map[string]any) error {
	cov, ok := doc["coverage"].(map[string]any)
	if !ok {
		return memContractErr("coverage", "expected object")
	}
	if err := memCheckObjectKeys(cov, memCoverageKeys, "", "coverage"); err != nil {
		return err
	}
	for _, k := range []string{"total_pids", "observed", "missing", "unobserved"} {
		if _, err := memCheckNat(cov[k], "coverage."+k); err != nil {
			return err
		}
	}
	if _, err := memCheckBool(cov["complete"], "coverage.complete"); err != nil {
		return err
	}
	if tr := cov["truncation_reason"]; tr != nil {
		s, ok := tr.(string)
		if !ok || (s != "deadline" && s != "process_limit") {
			return memContractErr("coverage.truncation_reason", "invalid truncation reason")
		}
	}
	budget, ok := doc["budget"].(map[string]any)
	if !ok {
		return memContractErr("budget", "expected object")
	}
	if err := memCheckObjectKeys(budget, memBudgetKeys, "", "budget"); err != nil {
		return err
	}
	if _, err := memCheckPos(budget["deadline_seconds"], "budget.deadline_seconds"); err != nil {
		return err
	}
	_, err := memCheckPos(budget["max_processes"], "budget.max_processes")
	return err
}

func memValidateRequestsAndLimitsSchema(doc map[string]any) error {
	reqs, ok := memStrictMapSlice(doc["protected_requests"])
	if !ok {
		return memContractErr("protected_requests", "expected array")
	}
	for i, req := range reqs {
		rp := fmt.Sprintf("protected_requests[%d]", i)
		if err := memCheckObjectKeys(req, memReqKeys, "", rp); err != nil {
			return err
		}
		if _, err := memCheckPos(req["pid"], rp+".pid"); err != nil {
			return err
		}
		if err := memCheckNullablePos(req["start_identity"], rp+".start_identity"); err != nil {
			return err
		}
		st, ok := req["status"].(string)
		if !ok || (st != "verified" && st != "unavailable") {
			return memContractErr(rp+".status", "invalid protection status")
		}
		if err := memCheckNullableLabel(req["reason"], rp+".reason"); err != nil {
			return err
		}
	}
	limits, ok := memStrictStringSlice(doc["limitations"])
	if !ok {
		return memContractErr("limitations", "expected string array")
	}
	for i, l := range limits {
		if len(l) == 0 {
			return memContractErr(fmt.Sprintf("limitations[%d]", i), "expected non-empty string")
		}
	}
	return nil
}
