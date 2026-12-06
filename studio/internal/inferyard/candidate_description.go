package inferyard

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type CandidateDescription struct {
	Definition string              `json:"definition"`
	Family     string              `json:"family"`
	Adapter    string              `json:"adapter"`
	Launch     CandidateLaunch     `json:"launch"`
	Assets     CandidateAssets     `json:"assets"`
	Endpoint   CandidateEndpoint   `json:"endpoint"`
	Conditions CandidateConditions `json:"conditions"`
	Generation CandidateGeneration `json:"generation"`
	Bound      bool                `json:"bound"`
}

type CandidateLaunch struct {
	Kind                   string            `json:"kind"`
	Argv                   []string          `json:"argv"`
	WorkingDirectory       *string           `json:"working_directory"`
	Environment            map[string]string `json:"environment"`
	Ownership              string            `json:"ownership"`
	LMSExecutable          string            `json:"lms_executable"`
	ModelsRoot             string            `json:"models_root"`
	ServedModel            string            `json:"served_model"`
	BackgroundArgv         []string          `json:"background_argv"`
	RequiresLoadedInstance bool              `json:"requires_loaded_instance"`
}

type CandidateFileAsset struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type CandidateInstallationAsset struct {
	Path              string `json:"path"`
	SHA256            string `json:"sha256"`
	DeclarationSHA256 string `json:"declaration_sha256"`
}

type CandidateModelAsset struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type CandidateAssets struct {
	Installation *CandidateInstallationAsset `json:"installation"`
	Engine       *CandidateFileAsset         `json:"engine"`
	Model        CandidateModelAsset         `json:"model"`
	Template     CandidateFileAsset          `json:"template"`
}

type CandidateEndpoint struct {
	URL               string `json:"url"`
	ServerPID         int64  `json:"server_pid"`
	ProcessStartTicks int64  `json:"process_start_ticks"`
	APIKeyEnv         string `json:"api_key_env"`
	BindingPath       string `json:"binding_path"`
	BindingSHA256     string `json:"binding_sha256"`
}

type CandidateConditions struct {
	ContextSize int64 `json:"context_size"`
}

type CandidateGeneration struct {
	MaxTokens     int64   `json:"max_tokens"`
	Temperature   float64 `json:"temperature"`
	ReasoningMode string  `json:"reasoning_mode,omitempty"`
}

var (
	candidateDigest      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	candidateVariable    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	candidateWindowsPath = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|\\\\[^\\/]+[\\/][^\\/]+[\\/])`)
)

func candidateHash(value string) bool { return candidateDigest.MatchString(value) }
func localFamily(value string) bool {
	return slices.Contains([]string{"llama-cpp", "mlx-lm", "vllm", "lmstudio", "polystrata", "strata", "ninfer"}, value)
}
func candidateText(value string) bool {
	return strings.TrimSpace(value) != "" && !strings.ContainsAny(value, "\x00\r\n")
}
func candidatePath(value string) bool {
	return candidateText(value) && (filepath.IsAbs(value) || strings.HasPrefix(value, "/") || candidateWindowsPath.MatchString(value))
}

func ParseCandidateDescription(raw []byte, exitCode int) (CandidateDescription, error) {
	invalid := errors.New("invalid candidate description")
	if exitCode != 0 {
		return CandidateDescription{}, invalid
	}
	r, err := parseStrictEnvelope(raw, "config describe")
	if err != nil || r.Status != "prepared" || r.Completeness != "complete" || r.EvidenceDir != nil || len(r.Limitations) != 0 {
		return CandidateDescription{}, invalid
	}
	return ParseCandidateDescriptionDetails(r.Details)
}

func ParseCandidateDescriptionDetails(rawDetails []byte) (CandidateDescription, error) {
	invalid := errors.New("invalid candidate description")
	data, err := validateUniqueJSONObject(rawDetails)
	if err != nil {
		return CandidateDescription{}, invalid
	}
	var result CandidateDescription
	if json.Unmarshal(data, &result) != nil {
		return CandidateDescription{}, invalid
	}
	local := result.Definition == "local-engine-description.v2"
	if !local && result.Definition != "engine-description.v1" {
		return CandidateDescription{}, invalid
	}
	keys := []string{"schema_version", "definition", "launch", "assets", "generation", "conditions", "endpoint", "model_requests_sent"}
	if local {
		keys = append(keys, "family", "safety", "bound", "effective_parameters", "effective_template", "effective_unknown_reason")
	} else {
		keys = append(keys, "adapter")
	}
	fields, ok := strictObject(data, keys, nil, false)
	if !ok {
		return CandidateDescription{}, invalid
	}
	var version, requests *int
	if json.Unmarshal(fields["schema_version"], &version) != nil || version == nil || *version != 3 ||
		json.Unmarshal(fields["model_requests_sent"], &requests) != nil || requests == nil || *requests != 0 {
		return CandidateDescription{}, invalid
	}
	if local {
		if !localFamily(result.Family) || !isJSONNull(fields["effective_parameters"]) || !isJSONNull(fields["effective_template"]) ||
			!bytes.Equal(bytes.TrimSpace(fields["effective_unknown_reason"]), []byte(`"requires_live_engine_observation"`)) ||
			!isStrictBoolJSON(fields["bound"]) || !validCandidateSafety(fields["safety"]) {
			return CandidateDescription{}, invalid
		}
	} else if !slices.Contains([]string{ContextSpeedAdapter, "llama_cpp_b11146_v1", "kvmem", "ninfer"}, result.Adapter) {
		return CandidateDescription{}, invalid
	}
	if !validCandidateLaunch(fields["launch"], result.Launch, local, result.Family) ||
		!validCandidateAssets(fields["assets"], result.Assets, local) ||
		!validCandidateEndpoint(fields["endpoint"], result.Endpoint, local, result.Bound) ||
		!validCandidateParameters(fields, local, result.Family) {
		return CandidateDescription{}, invalid
	}
	if !local && result.Launch.Argv[0] != result.Assets.Engine.Path {
		return CandidateDescription{}, invalid
	}
	return result, nil
}

func validCandidateLaunch(raw []byte, launch CandidateLaunch, local bool, family string) bool {
	keys := []string{"kind", "working_directory", "environment", "ownership"}
	lmstudio := local && family == "lmstudio"
	argvKey := "argv"
	if lmstudio {
		argvKey = "background_argv"
		keys = append(keys, "lms_executable", "models_root", "background_argv", "served_model", "requires_loaded_instance")
	} else {
		keys = append(keys, "argv")
	}
	fields, ok := strictObject(raw, keys, nil, false)
	if !ok || launch.Ownership != "operator" {
		return false
	}
	if local {
		if launch.WorkingDirectory == nil || !candidatePath(*launch.WorkingDirectory) || launch.Environment == nil {
			return false
		}
		var envRaw map[string]json.RawMessage
		if json.Unmarshal(fields["environment"], &envRaw) != nil {
			return false
		}
		for k, v := range envRaw {
			if isJSONNull(v) || !candidateVariable.MatchString(k) || strings.ContainsRune(launch.Environment[k], 0) {
				return false
			}
		}
	} else if launch.WorkingDirectory != nil || launch.Environment != nil {
		return false
	}
	argv := launch.Argv
	if lmstudio {
		if launch.Kind != "lmstudio" || !candidatePath(launch.LMSExecutable) || !candidatePath(launch.ModelsRoot) || !candidateText(launch.ServedModel) || !launch.RequiresLoadedInstance {
			return false
		}
		argv = launch.BackgroundArgv
	} else if launch.Kind != "direct_process" {
		return false
	}
	if len(argv) == 0 || !candidatePath(argv[0]) {
		return false
	}
	for _, arg := range argv {
		if strings.ContainsRune(arg, '\x00') {
			return false
		}
	}
	var rawArgs []*string
	if json.Unmarshal(fields[argvKey], &rawArgs) != nil {
		return false
	}
	return !slices.Contains(rawArgs, nil)
}

func validCandidateAssets(raw []byte, assets CandidateAssets, local bool) bool {
	keys := []string{"model", "template"}
	if local {
		keys = append(keys, "installation")
	} else {
		keys = append(keys, "engine")
	}
	fields, ok := strictObject(raw, keys, nil, true)
	if !ok || !exactKeys(fields["template"], "path", "sha256") || !candidatePath(assets.Template.Path) || !candidateHash(assets.Template.SHA256) ||
		!exactKeys(fields["model"], "path", "kind") || !candidatePath(assets.Model.Path) {
		return false
	}
	if local {
		a := assets.Installation
		return a != nil && exactKeys(fields["installation"], "path", "sha256", "declaration_sha256") &&
			candidatePath(a.Path) && candidateHash(a.SHA256) && candidateHash(a.DeclarationSHA256) &&
			slices.Contains([]string{"gguf", "directory", "strata"}, assets.Model.Kind)
	}
	return assets.Engine != nil && exactKeys(fields["engine"], "path", "sha256") &&
		candidatePath(assets.Engine.Path) && candidateHash(assets.Engine.SHA256) &&
		slices.Contains([]string{"gguf", "ninfer"}, assets.Model.Kind)
}

func validCandidateEndpoint(raw []byte, endpoint CandidateEndpoint, local, bound bool) bool {
	optional := []string{"api_key_env"}
	if local {
		optional = append(optional, "binding_path", "binding_sha256")
	}
	fields, ok := strictObject(raw, []string{"url", "server_pid", "process_start_ticks"}, optional, true)
	if !ok || endpoint.ServerPID <= 0 || endpoint.ProcessStartTicks <= 0 {
		return false
	}
	u, err := url.Parse(endpoint.URL)
	if err != nil || !slices.Contains([]string{"http", "https"}, u.Scheme) || (u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback()) ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(endpoint.URL, "?#\r\n\t ") {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return false
		}
	}
	if _, ok := fields["api_key_env"]; ok && !candidateVariable.MatchString(endpoint.APIKeyEnv) {
		return false
	}
	_, hasPath := fields["binding_path"]
	_, hasHash := fields["binding_sha256"]
	return hasPath == hasHash && (!local || bound == hasPath) && (!hasPath || (candidatePath(endpoint.BindingPath) && candidateHash(endpoint.BindingSHA256)))
}

func validCandidateParameters(fields map[string]json.RawMessage, local bool, family string) bool {
	var cond struct {
		ContextSize *int64 `json:"context_size"`
	}
	var gen struct {
		MaxTokens     *int64   `json:"max_tokens"`
		Temperature   *float64 `json:"temperature"`
		ReasoningMode string   `json:"reasoning_mode"`
	}
	if json.Unmarshal(fields["conditions"], &cond) != nil || cond.ContextSize == nil || *cond.ContextSize <= 0 ||
		json.Unmarshal(fields["generation"], &gen) != nil || gen.MaxTokens == nil || *gen.MaxTokens <= 0 || *gen.MaxTokens > *cond.ContextSize ||
		gen.Temperature == nil || *gen.Temperature < 0 {
		return false
	}
	if !local {
		return true
	}
	maxCtx := int64(32768)
	if IsStrataServerFamily(family) {
		maxCtx = 524288
	}
	if *gen.Temperature != 0 || *gen.MaxTokens > 32768 || *cond.ContextSize > maxCtx {
		return false
	}
	genFields, ok := strictObject(fields["generation"], []string{"temperature", "max_tokens"}, []string{"reasoning_mode"}, true)
	if !ok {
		return false
	}
	if _, has := genFields["reasoning_mode"]; has && !slices.Contains([]string{"off", "on"}, gen.ReasoningMode) {
		return false
	}
	return true
}

func validCandidateSafety(raw []byte) bool {
	var value struct {
		Interval    float64 `json:"interval_seconds"`
		Environment bool    `json:"check_environment"`
	}
	return decodeStrictShape(raw, &value) == nil && value.Interval >= 0.1 && value.Interval <= 5
}
