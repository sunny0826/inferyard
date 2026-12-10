package platforms

import "fmt"

var (
	memOwnerKeys = map[string]bool{"relation": true, "session_id": true, "missing_reason": true}
	memMacProcKeys = map[string]bool{
		"pid": true, "start_identity": true, "identity_source": true, "parent_pid": true,
		"parent_start_identity": true, "parent_identity_missing_reason": true,
		"display_name": true, "rss": true, "missing_reason": true,
		"group_id": true, "decision": true,
	}
	memWinProcKeys = map[string]bool{
		"pid": true, "start_identity": true, "identity_source": true, "parent_pid": true,
		"parent_start_identity": true, "parent_identity_missing_reason": true,
		"display_name": true, "rss": true, "missing_reason": true,
		"group_id": true, "decision": true, "private_commit": true, "ownership": true,
	}
	memMacGroupKeys = map[string]bool{
		"group_id": true, "display_name": true, "member_pids": true, "root_pids": true,
		"grouping_source": true, "rss_known_bytes": true, "rss_total_bytes": true,
		"rss_complete": true, "decision": true,
	}
	memWinGroupKeys = map[string]bool{
		"group_id": true, "display_name": true, "member_pids": true, "root_pids": true,
		"grouping_source": true, "rss_known_bytes": true, "rss_total_bytes": true,
		"rss_complete": true, "decision": true, "private_commit_known_bytes": true,
		"private_commit_total_bytes": true, "private_commit_complete": true,
	}
)

func memValidateProcessesSchema(raw any, windows bool) error {
	procs, ok := memStrictMapSlice(raw)
	if !ok {
		return memContractErr("processes", "expected array")
	}
	allowed := memMacProcKeys
	optional := "parent_identity_missing_reason"
	if windows {
		allowed = memWinProcKeys
		optional = ""
	}
	for i, row := range procs {
		pp := fmt.Sprintf("processes[%d]", i)
		if err := memCheckObjectKeys(row, allowed, optional, pp); err != nil {
			return err
		}
		if _, err := memCheckNat(row["pid"], pp+".pid"); err != nil {
			return err
		}
		if err := memCheckNullablePos(row["start_identity"], pp+".start_identity"); err != nil {
			return err
		}
		if err := memCheckLabel(row["identity_source"], pp+".identity_source"); err != nil {
			return err
		}
		if _, err := memCheckNat(row["parent_pid"], pp+".parent_pid"); err != nil {
			return err
		}
		if err := memCheckNullablePos(row["parent_start_identity"], pp+".parent_start_identity"); err != nil {
			return err
		}
		if err := memCheckNullableLabel(row["parent_identity_missing_reason"], pp+".parent_identity_missing_reason"); err != nil {
			return err
		}
		if err := memCheckLabel(row["display_name"], pp+".display_name"); err != nil {
			return err
		}
		if err := memCheckReadingSchema(row["rss"], pp+".rss"); err != nil {
			return err
		}
		if err := memCheckNullableLabel(row["missing_reason"], pp+".missing_reason"); err != nil {
			return err
		}
		if err := memCheckNullableLabel(row["group_id"], pp+".group_id"); err != nil {
			return err
		}
		if err := memCheckDecisionSchema(row["decision"], pp+".decision"); err != nil {
			return err
		}
		if windows {
			if err := memValidateWindowsProcExtraSchema(row, pp); err != nil {
				return err
			}
		}
	}
	return nil
}

func memValidateWindowsProcExtraSchema(row map[string]any, pp string) error {
	if err := memCheckReadingSchema(row["private_commit"], pp+".private_commit"); err != nil {
		return err
	}
	own, ok := row["ownership"].(map[string]any)
	if !ok {
		return memContractErr(pp+".ownership", "expected object")
	}
	if err := memCheckObjectKeys(own, memOwnerKeys, "", pp+".ownership"); err != nil {
		return err
	}
	rel, ok := own["relation"].(string)
	if !ok || (rel != "same_account" && rel != "other_account" && rel != "unknown") {
		return memContractErr(pp+".ownership.relation", "invalid ownership relation")
	}
	if err := memCheckNullableNat(own["session_id"], pp+".ownership.session_id"); err != nil {
		return err
	}
	return memCheckNullableLabel(own["missing_reason"], pp+".ownership.missing_reason")
}

func memValidateGroupsSchema(raw any, windows bool) error {
	groups, ok := memStrictMapSlice(raw)
	if !ok {
		return memContractErr("groups", "expected array")
	}
	allowed := memMacGroupKeys
	if windows {
		allowed = memWinGroupKeys
	}
	for i, g := range groups {
		gp := fmt.Sprintf("groups[%d]", i)
		if err := memCheckObjectKeys(g, allowed, "", gp); err != nil {
			return err
		}
		if err := memCheckLabel(g["group_id"], gp+".group_id"); err != nil {
			return err
		}
		if err := memCheckLabel(g["display_name"], gp+".display_name"); err != nil {
			return err
		}
		members, ok := memStrictNatSlice(g["member_pids"])
		if !ok || len(members) < 1 {
			return memContractErr(gp+".member_pids", "expected non-empty nat array")
		}
		if _, ok := memStrictNatSlice(g["root_pids"]); !ok {
			return memContractErr(gp+".root_pids", "expected nat array")
		}
		gs, _ := g["grouping_source"].(string)
		if windows {
			if gs != "verified_executable_owner_session" {
				return memContractErr(gp+".grouping_source", "invalid grouping source")
			}
			if _, err := memCheckNat(g["private_commit_known_bytes"], gp+".private_commit_known_bytes"); err != nil {
				return err
			}
			if err := memCheckNullableNat(g["private_commit_total_bytes"], gp+".private_commit_total_bytes"); err != nil {
				return err
			}
			if _, err := memCheckBool(g["private_commit_complete"], gp+".private_commit_complete"); err != nil {
				return err
			}
		} else if gs != "verified_bundle" && gs != "verified_bundle_and_parent" {
			return memContractErr(gp+".grouping_source", "invalid grouping source")
		}
		if _, err := memCheckNat(g["rss_known_bytes"], gp+".rss_known_bytes"); err != nil {
			return err
		}
		if err := memCheckNullableNat(g["rss_total_bytes"], gp+".rss_total_bytes"); err != nil {
			return err
		}
		if _, err := memCheckBool(g["rss_complete"], gp+".rss_complete"); err != nil {
			return err
		}
		if err := memCheckDecisionSchema(g["decision"], gp+".decision"); err != nil {
			return err
		}
	}
	return nil
}

func memStrictMapSlice(v any) ([]map[string]any, bool) {
	switch x := v.(type) {
	case []map[string]any:
		return x, x != nil
	case []any:
		if x == nil {
			return nil, false
		}
		out := make([]map[string]any, len(x))
		for i, item := range x {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return nil, false
			}
			out[i] = m
		}
		return out, true
	default:
		return nil, false
	}
}

func memStrictStringSlice(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		return x, x != nil
	case []any:
		if x == nil {
			return nil, false
		}
		out := make([]string, len(x))
		for i, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}

func memStrictNatSlice(v any) ([]int, bool) {
	switch x := v.(type) {
	case []int:
		if x == nil {
			return nil, false
		}
		for _, n := range x {
			if n < 0 {
				return nil, false
			}
		}
		return x, true
	case []any:
		if x == nil {
			return nil, false
		}
		out := make([]int, len(x))
		for i, item := range x {
			n, ok := memStrictInt(item)
			if !ok || n < 0 {
				return nil, false
			}
			out[i] = int(n)
		}
		return out, true
	default:
		return nil, false
	}
}
