package platforms

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
)

func memRequireContract(ok bool, field, reason string) error {
	if !ok {
		return memContractErr(field, reason)
	}
	return nil
}

func memValidateReadingPair(reading map[string]any, field string) error {
	return memRequireContract(
		(reading["value"] == nil) == (reading["missing_reason"] != nil),
		field,
		"missing value requires reason; observed value must not have reason",
	)
}

func memValidateWindowsProcess(row map[string]any) error {
	priv, _ := row["private_commit"].(map[string]any)
	if err := memValidateReadingPair(priv, "processes.private_commit"); err != nil {
		return err
	}
	owner, _ := row["ownership"].(map[string]any)
	dec, _ := row["decision"].(map[string]any)
	if err := memRequireContract(dec["status"] != "review", "processes.decision", "executable identity does not prove application ownership"); err != nil {
		return err
	}
	if err := memRequireContract(row["missing_reason"] == nil || priv["value"] == nil, "processes.private_commit", "failed identity must discard measurement"); err != nil {
		return err
	}
	rel, _ := owner["relation"].(string)
	if err := memRequireContract((rel == "unknown") == (owner["missing_reason"] != nil), "processes.ownership", "unknown ownership requires reason"); err != nil {
		return err
	}
	if err := memRequireContract(rel == "unknown" || owner["session_id"] != nil, "processes.ownership", "known owner requires session"); err != nil {
		return err
	}
	if err := memRequireContract(row["group_id"] == nil || rel != "unknown", "processes.group_id", "unknown ownership must not establish executable group"); err != nil {
		return err
	}
	return memRequireContract(row["identity_source"] == memWindowsIdentitySource, "processes.identity_source", "wrong Windows identity source")
}

// ValidateMemoryCheckResult validates doc against both the memory_check schema
// and all cross-record semantic invariants from contracts/memory_check.py.
func ValidateMemoryCheckResult(doc map[string]any) error {
	windows, err := memValidateDocumentSchema(doc)
	if err != nil {
		return err
	}
	procList, _ := memStrictMapSlice(doc["processes"])
	processes := make(map[int]map[string]any, len(procList))
	for _, r := range procList {
		pid, _ := memStrictInt(r["pid"])
		if _, dup := processes[int(pid)]; dup {
			return memContractErr("processes", "duplicate PID")
		}
		processes[int(pid)] = r
	}
	if windows {
		if err := memValidateWindowsParentLinks(processes); err != nil {
			return err
		}
	}
	groupList, _ := memStrictMapSlice(doc["groups"])
	groups := make(map[string]map[string]any, len(groupList))
	for _, g := range groupList {
		gid := memAsString(g["group_id"])
		if _, dup := groups[gid]; dup {
			return memContractErr("groups", "duplicate group")
		}
		groups[gid] = g
	}
	reqList, _ := memStrictMapSlice(doc["protected_requests"])
	if err := memValidateProtectedRequests(reqList, processes); err != nil {
		return err
	}
	memTotal, _ := doc["memory_total"].(map[string]any)
	memAvail, _ := doc["memory_available"].(map[string]any)
	if err := memValidateReadingPair(memTotal, "host_memory"); err != nil {
		return err
	}
	if err := memValidateReadingPair(memAvail, "host_memory"); err != nil {
		return err
	}
	if err := memValidateCoverageCounts(doc, processes, reqList, windows); err != nil {
		return err
	}
	members, err := memValidateGroupsCross(groups, processes, windows)
	if err != nil {
		return err
	}
	return memValidateProcessesCross(processes, groups, members, windows)
}

func memValidateWindowsParentLinks(processes map[int]map[string]any) error {
	for _, row := range processes {
		ppid64, _ := memStrictInt(row["parent_pid"])
		parent := processes[int(ppid64)]
		ident, hasIdent := memStrictInt(row["parent_start_identity"])
		if hasIdent {
			rs, hasRS := memStrictInt(row["start_identity"])
			parentMatch := true
			if parent != nil && parent["start_identity"] != nil {
				ps, hasPS := memStrictInt(parent["start_identity"])
				parentMatch = hasPS && ps == ident
			}
			if !hasRS || ident > rs || !parentMatch {
				return memContractErr("processes.parent_start_identity", "invalid parent identity")
			}
		}
		if ppid64 != 0 && row["missing_reason"] == nil && !hasIdent && row["parent_identity_missing_reason"] == nil {
			return memContractErr("processes.parent_identity_missing_reason", "unavailable parent identity requires reason")
		}
	}
	return nil
}

func memValidateProtectedRequests(reqs []map[string]any, processes map[int]map[string]any) error {
	seen := make(map[int]struct{}, len(reqs))
	for i, req := range reqs {
		pid64, _ := memStrictInt(req["pid"])
		pid := int(pid64)
		if _, dup := seen[pid]; dup {
			return memContractErr("protected_requests", "duplicate PID")
		}
		seen[pid] = struct{}{}
		field := fmt.Sprintf("protected_requests[%d]", i)
		verified := req["status"] == "verified"
		if verified {
			if req["start_identity"] == nil || req["reason"] != nil {
				return memContractErr(field, "inconsistent protection identity")
			}
			row := processes[pid]
			dec, _ := row["decision"].(map[string]any)
			if row == nil || !memNullableIntEqual(row["start_identity"], req["start_identity"]) || dec["status"] != "protected" {
				return memContractErr(field, "protection not represented")
			}
		} else if req["start_identity"] != nil || req["reason"] == nil {
			return memContractErr(field, "inconsistent protection identity")
		}
	}
	return nil
}

func memValidateCoverageCounts(
	doc map[string]any,
	processes map[int]map[string]any,
	reqs []map[string]any,
	windows bool,
) error {
	cov, _ := doc["coverage"].(map[string]any)
	var missing int64
	for _, r := range processes {
		if r["missing_reason"] != nil || r["parent_identity_missing_reason"] != nil {
			missing++
			continue
		}
		if windows && memWindowsMissing(r) {
			missing++
		}
	}
	obs, _ := memStrictInt(cov["observed"])
	miss, _ := memStrictInt(cov["missing"])
	unobs, _ := memStrictInt(cov["unobserved"])
	tot, _ := memStrictInt(cov["total_pids"])
	comp, _ := cov["complete"].(bool)
	allReqVerified := true
	for _, req := range reqs {
		if req["status"] != "verified" {
			allReqVerified = false
			break
		}
	}
	memTotal, _ := doc["memory_total"].(map[string]any)
	memAvail, _ := doc["memory_available"].(map[string]any)
	expectedComplete := missing == 0 && unobs == 0 && cov["truncation_reason"] == nil &&
		allReqVerified && memTotal["value"] != nil && memAvail["value"] != nil
	if err := memRequireContract(obs == int64(len(processes)), "coverage.observed", "count mismatch"); err != nil {
		return err
	}
	if err := memRequireContract(miss == missing, "coverage.missing", "count mismatch"); err != nil {
		return err
	}
	if err := memRequireContract(tot == obs+unobs, "coverage.total_pids", "count mismatch"); err != nil {
		return err
	}
	return memRequireContract(comp == expectedComplete, "coverage.complete", "inconsistent completeness")
}

func memValidateGroupsCross(
	groups map[string]map[string]any,
	processes map[int]map[string]any,
	windows bool,
) (map[int]struct{}, error) {
	members := make(map[int]struct{})
	for gid, group := range groups {
		pids, _ := memStrictNatSlice(group["member_pids"])
		localSet := make(map[int]struct{}, len(pids))
		rows := make([]map[string]any, 0, len(pids))
		for _, pid := range pids {
			if _, dup := localSet[pid]; dup {
				return nil, memContractErr("groups", "duplicate member")
			}
			if _, used := members[pid]; used {
				return nil, memContractErr("groups", "member in multiple groups")
			}
			row, exists := processes[pid]
			if !exists {
				return nil, memContractErr("groups", "unknown member")
			}
			localSet[pid] = struct{}{}
			members[pid] = struct{}{}
			rows = append(rows, row)
		}
		if err := memValidateSingleGroup(gid, group, rows, localSet, windows); err != nil {
			return nil, err
		}
	}
	return members, nil
}

func memValidateSingleGroup(
	gid string,
	group map[string]any,
	rows []map[string]any,
	localSet map[int]struct{},
	windows bool,
) error {
	roots := make([]int, 0)
	var rssKnown int64
	rssComp := true
	var privKnown int64
	privComp := true
	hasProt, hasUnk := false, false
	for _, r := range rows {
		if r["group_id"] != gid {
			return memContractErr("groups", "membership mismatch")
		}
		pid64, _ := memStrictInt(r["pid"])
		ppid64, _ := memStrictInt(r["parent_pid"])
		_, parentInGroup := localSet[int(ppid64)]
		if !parentInGroup || (windows && !memWindowsParentVerified(r, memFindInRows(rows, int(ppid64)))) {
			roots = append(roots, int(pid64))
		}
		rssMap, _ := r["rss"].(map[string]any)
		if rssMap["value"] == nil {
			rssComp = false
		} else if v, ok := memStrictInt(rssMap["value"]); ok {
			rssKnown += v
		}
		if windows {
			pMap, _ := r["private_commit"].(map[string]any)
			if pMap["value"] == nil {
				privComp = false
			} else if v, ok := memStrictInt(pMap["value"]); ok {
				privKnown += v
			}
		}
		dec, _ := r["decision"].(map[string]any)
		if dec["status"] == "protected" {
			hasProt = true
		} else if dec["status"] == "unknown" {
			hasUnk = true
		}
	}
	sort.Ints(roots)
	actualRoots, _ := memStrictNatSlice(group["root_pids"])
	if !slices.Equal(actualRoots, roots) {
		return memContractErr("groups.root_pids", "root mismatch")
	}
	if err := memCheckGroupMetric(group, "rss", rssKnown, rssComp, "groups"); err != nil {
		return err
	}
	if windows {
		if err := memCheckGroupMetric(group, "private_commit", privKnown, privComp, "groups.private_commit"); err != nil {
			return err
		}
	}
	expectedStatus := "review"
	if hasProt {
		expectedStatus = "protected"
	} else if hasUnk {
		expectedStatus = "unknown"
	}
	gDec, _ := group["decision"].(map[string]any)
	if gDec["status"] != expectedStatus {
		return memContractErr("groups.decision", "priority mismatch")
	}
	expReasons := make([]string, 0)
	for _, r := range rows {
		dec, _ := r["decision"].(map[string]any)
		if dec["status"] != expectedStatus {
			continue
		}
		for _, item := range memAsMapSlice(dec["reasons"]) {
			expReasons = append(expReasons, memReasonKey(item))
		}
	}
	gotReasons := make([]string, 0)
	for _, item := range memAsMapSlice(gDec["reasons"]) {
		gotReasons = append(gotReasons, memReasonKey(item))
	}
	sort.Strings(expReasons)
	sort.Strings(gotReasons)
	if !slices.Equal(gotReasons, expReasons) {
		return memContractErr("groups.decision.reasons", "reasons must represent member decisions")
	}
	return nil
}

func memFindInRows(rows []map[string]any, pid int) map[string]any {
	for _, r := range rows {
		if n, ok := memStrictInt(r["pid"]); ok && int(n) == pid {
			return r
		}
	}
	return nil
}

func memCheckGroupMetric(group map[string]any, field string, known int64, comp bool, errField string) error {
	gotKnown, _ := memStrictInt(group[field+"_known_bytes"])
	gotComp, _ := group[field+"_complete"].(bool)
	var expTotal any
	if comp {
		expTotal = known
	}
	if field == "rss" {
		if gotKnown != known {
			return memContractErr("groups.rss_known_bytes", "sum mismatch")
		}
		if gotComp != comp {
			return memContractErr("groups.rss_complete", "inconsistent sum")
		}
		if !memNullableIntEqual(group["rss_total_bytes"], expTotal) {
			return memContractErr("groups.rss_total_bytes", "inconsistent total")
		}
		return nil
	}
	if gotKnown != known || gotComp != comp || !memNullableIntEqual(group[field+"_total_bytes"], expTotal) {
		return memContractErr(errField, "inconsistent total")
	}
	return nil
}

func memReasonKey(item map[string]any) string {
	pidStr := "None"
	if n, ok := memStrictInt(item["pid"]); ok {
		pidStr = strconv.FormatInt(n, 10)
	}
	return pidStr + "\x00" + memAsString(item["code"])
}

func memValidateProcessesCross(
	processes map[int]map[string]any,
	groups map[string]map[string]any,
	members map[int]struct{},
	windows bool,
) error {
	for pid, row := range processes {
		rss, _ := row["rss"].(map[string]any)
		if err := memValidateReadingPair(rss, "processes.rss"); err != nil {
			return err
		}
		if windows {
			if err := memValidateWindowsProcess(row); err != nil {
				return err
			}
		}
		pMiss := row["parent_identity_missing_reason"]
		ppid64, _ := memStrictInt(row["parent_pid"])
		dec, _ := row["decision"].(map[string]any)
		if err := memRequireContract(row["start_identity"] != nil || row["missing_reason"] != nil, "processes.start_identity", "unavailable identity requires reason"); err != nil {
			return err
		}
		if err := memRequireContract((row["missing_reason"] == nil) == (rss["value"] != nil), "processes.rss", "failed identity must discard measurement"); err != nil {
			return err
		}
		if err := memRequireContract(ppid64 != 0 || row["parent_start_identity"] == nil, "processes.parent_start_identity", "no parent must not have identity"); err != nil {
			return err
		}
		for _, r := range memAsMapSlice(dec["reasons"]) {
			rpid, ok := memStrictInt(r["pid"])
			if !ok || int(rpid) != pid {
				return memContractErr("processes.decision.reasons", "reason must reference this process")
			}
		}
		if row["group_id"] != nil {
			gid := memAsString(row["group_id"])
			_, hasG := groups[gid]
			_, inM := members[pid]
			if !hasG || !inM {
				return memContractErr("processes.group_id", "unknown group")
			}
		}
		if pMiss != nil && (row["parent_start_identity"] != nil || row["start_identity"] == nil || row["missing_reason"] != nil) {
			return memContractErr("processes.parent_identity_missing_reason", "parent failure must not invalidate own identity or retain a parent edge")
		}
		if (row["missing_reason"] != nil || pMiss != nil) && dec["status"] == "review" {
			return memContractErr("processes.decision", "missing checks")
		}
		if dec["status"] == "review" && (row["group_id"] == nil || row["start_identity"] == nil) {
			return memContractErr("processes.decision", "review requires verified application identity")
		}
	}
	return nil
}
