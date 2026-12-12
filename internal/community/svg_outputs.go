package community

import (
	"fmt"
	"regexp"

	"inferyard/internal/analysis"
)

const (
	svgSuite          = "zh-svg-pelican"
	maxSubmissionSVGs = 4
	// Mirrors MAX_SVG_BYTES in the website's inferyard-submit edge function; larger artworks stay local.
	maxSubmissionSVGBytes = 64 * 1024
)

var submissionSVGCaseIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SubmissionSVG is one inspected SVG artwork attached to a zh-svg-pelican submission.
type SubmissionSVG struct {
	CaseID string `json:"case_id"`
	SVG    string `json:"svg"`
}

// evidenceSVGOutputs reads SVG artworks from the sealed run evidence itself, so CLI and Studio
// submissions agree regardless of where (or whether) a Studio report was written.
// The website deduplicates by manifest, so an unreadable run must fail instead of uploading without art.
func evidenceSVGOutputs(runDir string) ([]SubmissionSVG, error) {
	data, err := analysis.ReadTrial(runDir, analysis.ReadTrialOptions{})
	if err != nil {
		return nil, fmt.Errorf("svg_outputs_unavailable: %w", err)
	}
	return selectSubmissionSVGs(analysis.InspectSVGRequests(data)), nil
}

func selectSubmissionSVGs(outputs []analysis.SVGRequestOutput) []SubmissionSVG {
	var out []SubmissionSVG
	seen := map[string]bool{}
	for _, item := range outputs {
		if len(out) == maxSubmissionSVGs {
			break
		}
		if item.Status != "ok" || item.SVG == nil || *item.SVG == "" || len(*item.SVG) > maxSubmissionSVGBytes {
			continue
		}
		if !submissionSVGCaseIDRe.MatchString(item.CaseID) || seen[item.CaseID] {
			continue
		}
		seen[item.CaseID] = true
		out = append(out, SubmissionSVG{CaseID: item.CaseID, SVG: *item.SVG})
	}
	return out
}

// SharesSVG reports whether a run may include public gallery artwork.
func SharesSVG(bundleLabel string) bool {
	suite, _ := parseBundleLabelParts(bundleLabel)
	return normalizeSuiteName(suite) == svgSuite
}

// ShareableSVGCount reports how many artworks a submission of a run with this bundle label would attach.
func ShareableSVGCount(bundleLabel string, outputs []analysis.SVGRequestOutput) int {
	if !SharesSVG(bundleLabel) {
		return 0
	}
	return len(selectSubmissionSVGs(outputs))
}

func attachEvidenceSVGs(runDir string, fields *projectedRunFields) error {
	if fields.suite != svgSuite {
		return nil
	}
	svgs, err := evidenceSVGOutputs(runDir)
	if err != nil {
		return err
	}
	fields.svgOutputs = svgs
	return nil
}
