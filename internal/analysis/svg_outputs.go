package analysis

import "inferyard/internal/scoring"

// SVGRequestOutput is the inspected SVG artwork of one svg-category request in a trial.
type SVGRequestOutput struct {
	CaseID string
	Status string
	SVG    *string
	Bytes  int
}

// InspectSVGRequests extracts and validates the SVG answer of every svg-category request, in request order.
func InspectSVGRequests(data *TrialData) []SVGRequestOutput {
	out := []SVGRequestOutput{}
	for _, req := range data.Requests {
		if asString(req["category"]) != "svg" {
			continue
		}
		insp := scoring.InspectSVGContent(asString(req["content"]))
		out = append(out, SVGRequestOutput{CaseID: asString(req["case_id"]), Status: insp.Status, SVG: insp.SVG, Bytes: insp.Bytes})
	}
	return out
}
