package platforms

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"unicode"
)

func memDecision(status, code string, pid any) map[string]any {
	return map[string]any{
		"status": status,
		"reasons": []map[string]any{
			{"code": code, "pid": pid},
		},
	}
}

func memAncestors(pid int, rows map[int]map[string]any, requireMonotonic bool) map[int]struct{} {
	seen := make(map[int]struct{})
	for {
		row, ok := rows[pid]
		if !ok {
			break
		}
		if _, dup := seen[pid]; dup {
			break
		}
		seen[pid] = struct{}{}
		ppid64, okPPID := memStrictInt(row["parent_pid"])
		parent, hasParent := rows[int(ppid64)]
		startID, hasStart := memStrictInt(row["start_identity"])
		var parentStart int64
		var hasParentStart bool
		if hasParent {
			parentStart, hasParentStart = memStrictInt(parent["start_identity"])
		}
		rowParentStart, hasRowParentStart := memStrictInt(row["parent_start_identity"])
		if !okPPID || !hasParent ||
			row["parent_identity_missing_reason"] != nil ||
			!hasStart || !hasParentStart || !hasRowParentStart ||
			rowParentStart != parentStart ||
			(requireMonotonic && parentStart > startID) {
			break
		}
		nextPID, _ := memStrictInt(parent["pid"])
		pid = int(nextPID)
	}
	return seen
}

func memVerifyProtectPIDs(
	rows map[int]map[string]any,
	protectPIDs []int,
	protected map[int]string,
	requireNoMissing bool,
) []map[string]any {
	uniq := make(map[int]struct{}, len(protectPIDs))
	sorted := make([]int, 0, len(protectPIDs))
	for _, pid := range protectPIDs {
		if _, seen := uniq[pid]; !seen {
			uniq[pid] = struct{}{}
			sorted = append(sorted, pid)
		}
	}
	sort.Ints(sorted)
	requests := make([]map[string]any, 0, len(sorted))
	for _, pid := range sorted {
		row := rows[pid]
		startID, hasStart := int64(0), false
		if row != nil {
			startID, hasStart = memStrictInt(row["start_identity"])
		}
		verified := row != nil && hasStart && (!requireNoMissing || row["missing_reason"] == nil)
		var reqStart any
		status := "unavailable"
		var reason any = "protection_identity_unavailable"
		if verified {
			reqStart = startID
			status = "verified"
			reason = nil
			protected[pid] = "declared_protection"
		}
		requests = append(requests, map[string]any{
			"pid":            pid,
			"start_identity": reqStart,
			"status":         status,
			"reason":         reason,
		})
	}
	return requests
}

func memPropagateDescendants(
	sortedPIDs []int,
	rows map[int]map[string]any,
	protected map[int]string,
	excluded map[string]bool,
	requireMonotonic bool,
	snapshotRoots bool,
) {
	source := protected
	if snapshotRoots {
		source = make(map[int]string, len(protected))
		for k, v := range protected {
			source[k] = v
		}
	}
	for _, pid := range sortedPIDs {
		if _, already := protected[pid]; already {
			continue
		}
		anc := memAncestors(pid, rows, requireMonotonic)
		for a := range anc {
			if a == pid {
				continue
			}
			if reason := source[a]; !excluded[reason] {
				protected[pid] = "protected_descendant"
				break
			}
		}
	}
}

func memSanitizeDisplayName(displayName string) string {
	var b strings.Builder
	count := 0
	for _, r := range displayName {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			count++
			if count == 128 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return "unavailable"
	}
	return b.String()
}

func memPublicProcess(
	pid int,
	row map[string]any,
	identitySource string,
	displayName string,
	gid any,
	selected map[string]any,
	extra map[string]any,
) map[string]any {
	out := map[string]any{
		"pid":                            pid,
		"start_identity":                 row["start_identity"],
		"identity_source":                identitySource,
		"parent_pid":                     row["parent_pid"],
		"parent_start_identity":          row["parent_start_identity"],
		"parent_identity_missing_reason": row["parent_identity_missing_reason"],
		"display_name":                   memSanitizeDisplayName(displayName),
		"rss":                            row["rss"],
		"missing_reason":                 row["missing_reason"],
		"group_id":                       gid,
		"decision":                       selected,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func memGroupID(prefix, key string) string {
	sum := sha256.Sum256([]byte(key))
	return prefix + "-" + hex.EncodeToString(sum[:])[:24]
}

func memMetricSummary(members []map[string]any, field string) map[string]any {
	var known int64
	complete := true
	for _, m := range members {
		reading, _ := m[field].(map[string]any)
		if reading == nil || reading["value"] == nil {
			complete = false
			continue
		}
		if v, ok := memStrictInt(reading["value"]); ok {
			known += v
		} else {
			complete = false
		}
	}
	var total any
	if complete {
		total = known
	}
	return map[string]any{
		field + "_known_bytes": known,
		field + "_total_bytes": total,
		field + "_complete":    complete,
	}
}

func memGroupDecision(members []map[string]any, allowReview bool) map[string]any {
	hasProtected := false
	hasUnknown := false
	for _, m := range members {
		dec, _ := m["decision"].(map[string]any)
		st, _ := dec["status"].(string)
		if st == "protected" {
			hasProtected = true
		} else if st == "unknown" {
			hasUnknown = true
		}
	}
	status := "review"
	if hasProtected {
		status = "protected"
	} else if hasUnknown || !allowReview {
		status = "unknown"
	}
	reasons := make([]map[string]any, 0)
	for _, m := range members {
		dec, _ := m["decision"].(map[string]any)
		if st, _ := dec["status"].(string); st != status {
			continue
		}
		reasons = append(reasons, memAsMapSlice(dec["reasons"])...)
	}
	return map[string]any{"status": status, "reasons": reasons}
}

func memIndexRows(raw any, shallowCopy bool) (map[int]map[string]any, []int) {
	list := memAsMapSlice(raw)
	rows := make(map[int]map[string]any, len(list))
	for _, r := range list {
		pid64, ok := memStrictInt(r["pid"])
		if !ok {
			continue
		}
		if shallowCopy {
			cp := make(map[string]any, len(r))
			for k, v := range r {
				cp[k] = v
			}
			rows[int(pid64)] = cp
		} else {
			rows[int(pid64)] = r
		}
	}
	pids := make([]int, 0, len(rows))
	for pid := range rows {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	return rows, pids
}

func memMemberPIDs(members []map[string]any) (map[int]struct{}, []int) {
	set := make(map[int]struct{}, len(members))
	pids := make([]int, 0, len(members))
	for _, m := range members {
		mpid, _ := memStrictInt(m["pid"])
		set[int(mpid)] = struct{}{}
		pids = append(pids, int(mpid))
	}
	sort.Ints(pids)
	return set, pids
}

func memSortGroupsByRSS(groups []map[string]any) {
	sort.Slice(groups, func(i, j int) bool {
		ri, _ := memStrictInt(groups[i]["rss_known_bytes"])
		rj, _ := memStrictInt(groups[j]["rss_known_bytes"])
		if ri != rj {
			return ri > rj
		}
		return memAsString(groups[i]["group_id"]) < memAsString(groups[j]["group_id"])
	})
}

func memFirstNonEmpty(vals ...any) string {
	for _, v := range vals {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func memUIDEquals(v any, target int) bool {
	n, ok := memStrictInt(v)
	return ok && int(n) == target
}

func memNullableIntEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	na, okA := memStrictInt(a)
	nb, okB := memStrictInt(b)
	return okA && okB && na == nb
}

func memAsString(v any) string {
	s, _ := v.(string)
	return s
}

func memAsMapSlice(v any) []map[string]any {
	switch x := v.(type) {
	case []map[string]any:
		return x
	case []any:
		out := make([]map[string]any, 0, len(x))
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}
