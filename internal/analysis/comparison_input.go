package analysis

import (
	"fmt"
	"path/filepath"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func referenceIdentity(ref map[string]any) string {
	path, okP := ref["path"].(string)
	sha, okS := ref["sha256"].(string)
	if !okP || !okS || (len(ref) != 2 && len(ref) != 3) {
		raw, _ := canonicaljson.MarshalCompact(ref)
		return "raw:" + string(raw)
	}
	if len(ref) == 2 {
		return "file:" + path + "\x00" + sha
	}
	member, okM := ref["member"].(map[string]any)
	if !okM || len(member) != 3 {
		raw, _ := canonicaljson.MarshalCompact(ref)
		return "raw:" + string(raw)
	}
	mSHA, okMS := member["sha256"].(string)
	kind, okK := member["kind"].(string)
	if !okMS || !okK {
		raw, _ := canonicaljson.MarshalCompact(ref)
		return "raw:" + string(raw)
	}
	switch kind {
	case "input":
		if name, ok := member["name"].(string); ok {
			return fmt.Sprintf("mem:%s\x00%s\x00input\x00%s\x00%s", path, sha, name, mSHA)
		}
	case "observation":
		if seq, ok := strictInt(member["seq"]); ok {
			return fmt.Sprintf("mem:%s\x00%s\x00observation\x00%d\x00%s", path, sha, seq, mSHA)
		}
	case "request":
		if rid, ok := member["request_id"].(string); ok {
			return fmt.Sprintf("mem:%s\x00%s\x00request\x00%s\x00%s", path, sha, rid, mSHA)
		}
	}
	raw, _ := canonicaljson.MarshalCompact(ref)
	return "raw:" + string(raw)
}

// VerifyMetricReferences verifies every distinct physical or layout-2 member evidence reference
// across observations once per read, matching comparison_input.verify_metric_references.
func VerifyMetricReferences(root string, trial *evidence.TrialEvidence, observations []map[string]any) error {
	checked := map[string]bool{}
	cachedTrials := map[string]*evidence.TrialEvidence{}
	for _, metric := range observations {
		refs := asMapSlice(metric["evidence_refs"])
		for _, ref := range refs {
			ident := referenceIdentity(ref)
			if checked[ident] {
				continue
			}
			activeTrial := trial
			if activeTrial == nil && ref["member"] != nil {
				if p, ok := ref["path"].(string); ok {
					if target, lErr := evidence.LocalFile(root, p); lErr == nil {
						parentDir := filepath.Dir(target)
						if cached, hit := cachedTrials[parentDir]; hit {
							activeTrial = cached
						} else if loaded, loadErr := evidence.LoadTrialEvidence(parentDir, evidence.LoadOptions{AllowUnsealed: true}); loadErr == nil {
							cachedTrials[parentDir] = loaded
							activeTrial = loaded
						}
					}
				}
			}
			if err := evidence.VerifyReference(root, ref, activeTrial); err != nil {
				return err
			}
			checked[ident] = true
		}
	}
	return nil
}

// ComparisonInput loads and verifies a trial directory and binds its source reference,
// matching cli/src/inferyard/analysis/comparison_input.py:comparison_input.
func ComparisonInput(root string, bindUnsealed bool) (*TrialData, error) {
	td, err := ReadTrial(root, ReadTrialOptions{AllowUnsealed: true})
	if err != nil {
		return nil, err
	}
	if err := VerifyMetricReferences(td.Root, td.Evidence, asMapSlice(td.Summary["metric_observations"])); err != nil {
		return nil, err
	}
	var manifestSHA any
	if td.HasManifestSHA256 {
		manifestSHA = td.ManifestSHA256
	}
	ref := map[string]any{
		"run_id":          td.Run["run_id"],
		"path":            td.Root,
		"manifest_sha256": manifestSHA,
	}
	if bindUnsealed && manifestSHA == nil {
		dig, err := canonicaljson.Digest(td.ComparisonMap(), true)
		if err != nil {
			return nil, err
		}
		ref["unsealed_content_sha256"] = dig
	}
	td.SourceRef = ref
	return td, nil
}
