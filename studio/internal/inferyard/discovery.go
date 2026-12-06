package inferyard

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
)

type DiscoveredEndpoint struct {
	URL               string   `json:"url"`
	Health            *string  `json:"health"`
	Models            []string `json:"models" strict:"nullable,trim"`
	Reason            *string  `json:"reason"`
	AmbiguousListener bool     `json:"ambiguous_listener"`
	EngineFamily      *string  `json:"engine_family,omitempty"`
	Loaded            *bool    `json:"loaded,omitempty"`
	MaxContext        *int64   `json:"max_context,omitempty" strict:"pos"`
}

type DiscoveredService struct {
	PID               int64                `json:"pid" strict:"pos"`
	ProcessName       string               `json:"process_name" strict:"trim"`
	ProcessStartTicks int64                `json:"process_start_ticks" strict:"pos"`
	Endpoints         []DiscoveredEndpoint `json:"endpoints" strict:"nonempty"`
}

type ServiceDiscovery struct {
	Services    []DiscoveredService
	Limitations []string
	Status      string
}

var discoveryReasons = []string{
	"models_timeout", "models_unreachable", "models_http_1xx", "models_http_3xx",
	"models_http_4xx", "models_http_5xx", "models_invalid_response", "models_empty",
	"models_response_too_large", "health_timeout", "health_unreachable",
}

var discoveryLimitations = []string{
	"listener_table_incomplete", "listener_ownership_incomplete", "process_identity_unavailable",
	"listener_enumeration_failed", "service_discovery_unsupported_platform", "service_discovery_error",
}

func ParseServiceDiscovery(raw []byte, exitCode int) (ServiceDiscovery, error) {
	invalid := errors.New("invalid service discovery result")
	r, err := parseStrictEnvelope(raw, "service discover")
	if err != nil || r.EvidenceDir != nil {
		return ServiceDiscovery{}, invalid
	}
	if exitCode == 2 || exitCode == 130 {
		status := "blocked"
		if exitCode == 130 {
			status = "interrupted"
		}
		if r.Status != status || r.Completeness != "incomplete" || len(r.Limitations) == 0 {
			return ServiceDiscovery{}, invalid
		}
		if exitCode == 130 && (len(r.Limitations) != 1 || r.Limitations[0] != "cancelled") {
			return ServiceDiscovery{}, invalid
		}
		return ServiceDiscovery{Services: []DiscoveredService{}, Limitations: r.Limitations, Status: status}, nil
	}
	status, complete := "", "incomplete"
	switch exitCode {
	case 0:
		status, complete = "discovered", "complete"
	case 3:
		status = "partial"
	case 4:
		status = "error"
	default:
		return ServiceDiscovery{}, invalid
	}
	if r.Status != status || r.Completeness != complete || (exitCode == 0) != (len(r.Limitations) == 0) {
		return ServiceDiscovery{}, invalid
	}
	for _, code := range r.Limitations {
		if !slices.Contains(discoveryLimitations, code) {
			return ServiceDiscovery{}, invalid
		}
	}
	var details struct {
		Services          []DiscoveredService `json:"services"`
		ModelRequestsSent int                 `json:"model_requests_sent"`
	}
	if err := decodeStrictShape(r.Details, &details); err != nil || details.ModelRequestsSent != 0 {
		return ServiceDiscovery{}, invalid
	}
	for _, service := range details.Services {
		for _, endpoint := range service.Endpoints {
			if !validDiscoveryEndpoint(endpoint) {
				return ServiceDiscovery{}, invalid
			}
		}
	}
	return ServiceDiscovery{Services: details.Services, Limitations: r.Limitations, Status: status}, nil
}

func validDiscoveryEndpoint(e DiscoveredEndpoint) bool {
	u, err := url.Parse(e.URL)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	if e.Health != nil && !slices.Contains([]string{"1xx", "2xx", "3xx", "4xx", "5xx"}, *e.Health) {
		return false
	}
	if e.Reason != nil && !slices.Contains(discoveryReasons, *e.Reason) {
		return false
	}
	if e.EngineFamily != nil && !localFamily(*e.EngineFamily) {
		return false
	}
	if e.Models == nil {
		return e.Reason != nil && strings.HasPrefix(*e.Reason, "models_")
	}
	if len(e.Models) == 0 || (e.Reason != nil && !strings.HasPrefix(*e.Reason, "health_")) {
		return false
	}
	seen := make(map[string]bool, len(e.Models))
	for _, name := range e.Models {
		if seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}
