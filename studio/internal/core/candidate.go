package core

type CandidateAssets struct {
	ModelPath          string `json:"model_path"`
	EnginePath         string `json:"engine_path"`
	InstallationSHA256 string `json:"installation_sha256,omitempty"`
}

func (s *Service) CandidateAssets(candidate string) (CandidateAssets, *ApiError) {
	description, failure := s.DescribeCandidate(s.ctx, candidate)
	if failure != nil {
		return CandidateAssets{}, failure
	}
	result := CandidateAssets{ModelPath: description.Assets.Model.Path}
	if description.Assets.Installation != nil {
		result.InstallationSHA256 = description.Assets.Installation.DeclarationSHA256
	} else if description.Assets.Engine != nil {
		result.EnginePath = description.Assets.Engine.Path
	}
	return result, nil
}
