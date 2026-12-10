package hostlock

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
)

var dirtyFieldKeys = []string{
	"dirty_token", "run_id", "kind", "endpoint",
	"server_pid", "process_start_ticks", "request_id",
}

// DecodeRawState strictly parses UTF-8 JSON into an object and strips legacy "migration".
func DecodeRawState(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, newError(ErrCodeInvalidHostState, "host state is not valid UTF-8", nil)
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, newError(ErrCodeInvalidHostState, "invalid host state JSON", err)
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, newError(ErrCodeInvalidHostState, "host state must be a JSON object", nil)
	}
	delete(obj, "migration")
	return obj, nil
}

// ParseState strictly decodes and validates full-schema host state bytes matching host_files.py.
func ParseState(raw []byte) (*State, error) {
	obj, err := DecodeRawState(raw)
	if err != nil {
		return nil, err
	}
	return validateStateMap(obj)
}

func validateStateMap(obj map[string]any) (*State, error) {
	ver, ok := strictInt64(obj["schema_version"])
	if !ok || ver != SchemaVersion {
		return nil, newError(ErrCodeInvalidHostState, "schema_version must be integer 1", nil)
	}
	dirty, ok := obj["dirty"].(bool)
	if !ok {
		return nil, newError(ErrCodeInvalidHostState, "dirty must be boolean", nil)
	}
	st := &State{SchemaVersion: SchemaVersion, Dirty: dirty}
	if dirty || hasAnyDirtyKey(obj) {
		if err := populateDirtyFields(obj, st); err != nil {
			return nil, err
		}
	}
	if rawLocal, exists := obj["local_service"]; exists {
		local, err := parseLocalServiceValue(rawLocal)
		if err != nil {
			return nil, err
		}
		st.LocalService = local
	}
	return st, nil
}

func hasAnyDirtyKey(obj map[string]any) bool {
	for _, key := range dirtyFieldKeys {
		if _, exists := obj[key]; exists {
			return true
		}
	}
	return false
}

func populateDirtyFields(obj map[string]any, st *State) error {
	for _, key := range dirtyFieldKeys {
		if _, exists := obj[key]; !exists {
			return newError(ErrCodeInvalidHostState, "missing required dirty field "+key, nil)
		}
	}
	var err error
	if st.DirtyToken, err = requireNonEmptyString(obj, "dirty_token"); err != nil {
		return err
	}
	if st.RunID, err = requireNonEmptyString(obj, "run_id"); err != nil {
		return err
	}
	if st.Kind, err = requireNonEmptyString(obj, "kind"); err != nil {
		return err
	}
	if st.Endpoint, err = requireNonEmptyString(obj, "endpoint"); err != nil {
		return err
	}
	if st.RequestID, err = requireNonEmptyString(obj, "request_id"); err != nil {
		return err
	}
	if st.ServerPID, err = requirePositiveInt64(obj, "server_pid"); err != nil {
		return err
	}
	st.ProcessStartTicks, err = requirePositiveInt64(obj, "process_start_ticks")
	return err
}

func parseLocalServiceValue(raw any) (*LocalService, error) {
	local, ok := raw.(map[string]any)
	if !ok {
		return nil, newError(ErrCodeInvalidHostState, "local_service must be an object", nil)
	}
	def, ok := local["definition"].(string)
	if !ok || def != LocalServiceDefinition {
		return nil, newError(ErrCodeInvalidHostState, "invalid local_service definition", nil)
	}
	digest, ok := local["scope_sha256"].(string)
	if !ok || !isLowerHex64(digest) {
		return nil, newError(ErrCodeInvalidHostState, "invalid local_service scope_sha256", nil)
	}
	svc, err := parseServiceProcessValue(local["service"])
	if err != nil {
		return nil, err
	}
	return &LocalService{Definition: def, ScopeSHA256: digest, Service: svc}, nil
}

func parseServiceProcessValue(raw any) (ServiceProcess, error) {
	svcObj, ok := raw.(map[string]any)
	if !ok {
		return ServiceProcess{}, newError(ErrCodeInvalidHostState, "local_service.service must be an object", nil)
	}
	pid, err := requirePositiveInt64(svcObj, "pid")
	if err != nil {
		return ServiceProcess{}, err
	}
	ticks, err := requirePositiveInt64(svcObj, "start_ticks")
	if err != nil {
		return ServiceProcess{}, err
	}
	rawWorkers, ok := svcObj["workers"].([]any)
	if !ok {
		return ServiceProcess{}, newError(ErrCodeInvalidHostState, "local_service.service.workers must be a list", nil)
	}
	workers := make([]WorkerProcess, 0, len(rawWorkers))
	for _, item := range rawWorkers {
		w, err := parseWorkerValue(item)
		if err != nil {
			return ServiceProcess{}, err
		}
		workers = append(workers, w)
	}
	return ServiceProcess{PID: pid, StartTicks: ticks, Workers: workers}, nil
}

func parseWorkerValue(raw any) (WorkerProcess, error) {
	wObj, ok := raw.(map[string]any)
	if !ok {
		return WorkerProcess{}, newError(ErrCodeInvalidHostState, "worker entry must be an object", nil)
	}
	pid, err := requirePositiveInt64(wObj, "pid")
	if err != nil {
		return WorkerProcess{}, err
	}
	ticks, err := requirePositiveInt64(wObj, "start_ticks")
	if err != nil {
		return WorkerProcess{}, err
	}
	return WorkerProcess{PID: pid, StartTicks: ticks}, nil
}

// Validate verifies that a Go State struct satisfies the full host state schema.
func (s State) Validate() error {
	if s.SchemaVersion != SchemaVersion {
		return newError(ErrCodeInvalidHostState, "schema_version must be 1", nil)
	}
	if s.Dirty || s.hasAnyDirtyField() {
		if err := s.validateDirtyFields(); err != nil {
			return err
		}
	}
	if s.LocalService != nil {
		return validateLocalServiceStruct(s.LocalService)
	}
	return nil
}

func (s State) hasAnyDirtyField() bool {
	return s.DirtyToken != "" || s.RunID != "" || s.Kind != "" ||
		s.Endpoint != "" || s.RequestID != "" || s.ServerPID != 0 || s.ProcessStartTicks != 0
}

func (s State) validateDirtyFields() error {
	if s.DirtyToken == "" || s.RunID == "" || s.Kind == "" || s.Endpoint == "" || s.RequestID == "" {
		return newError(ErrCodeInvalidHostState, "all dirty string fields must be non-empty", nil)
	}
	if s.ServerPID <= 0 || s.ProcessStartTicks <= 0 {
		return newError(ErrCodeInvalidHostState, "server_pid and process_start_ticks must be > 0", nil)
	}
	return nil
}

func validateLocalServiceStruct(ls *LocalService) error {
	if ls.Definition != LocalServiceDefinition || !isLowerHex64(ls.ScopeSHA256) {
		return newError(ErrCodeInvalidHostState, "invalid local_service header", nil)
	}
	if ls.Service.PID <= 0 || ls.Service.StartTicks <= 0 || ls.Service.Workers == nil {
		return newError(ErrCodeInvalidHostState, "invalid local_service.service", nil)
	}
	for _, w := range ls.Service.Workers {
		if w.PID <= 0 || w.StartTicks <= 0 {
			return newError(ErrCodeInvalidHostState, "invalid local_service worker", nil)
		}
	}
	return nil
}

// MarshalCanonical validates and encodes State as compact canonical JSON matching Python json_bytes.
func (s State) MarshalCanonical() ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	doc := map[string]any{"schema_version": s.SchemaVersion, "dirty": s.Dirty}
	if s.Dirty || s.hasAnyDirtyField() {
		doc["dirty_token"] = s.DirtyToken
		doc["run_id"] = s.RunID
		doc["kind"] = s.Kind
		doc["endpoint"] = s.Endpoint
		doc["server_pid"] = s.ServerPID
		doc["process_start_ticks"] = s.ProcessStartTicks
		doc["request_id"] = s.RequestID
	}
	if s.LocalService != nil {
		doc["local_service"] = localServiceToMap(s.LocalService)
	}
	return canonicaljson.MarshalCompact(doc)
}

func localServiceToMap(ls *LocalService) map[string]any {
	workers := make([]map[string]any, 0, len(ls.Service.Workers))
	for _, w := range ls.Service.Workers {
		workers = append(workers, map[string]any{"pid": w.PID, "start_ticks": w.StartTicks})
	}
	return map[string]any{
		"definition":   ls.Definition,
		"scope_sha256": ls.ScopeSHA256,
		"service": map[string]any{
			"pid":         ls.Service.PID,
			"start_ticks": ls.Service.StartTicks,
			"workers":     workers,
		},
	}
}

func strictInt64(v any) (int64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(string(num), 10, 64)
	return n, err == nil
}

func requireNonEmptyString(obj map[string]any, key string) (string, error) {
	val, ok := obj[key].(string)
	if !ok || val == "" {
		return "", newError(ErrCodeInvalidHostState, key+" must be a non-empty string", nil)
	}
	return val, nil
}

func requirePositiveInt64(obj map[string]any, key string) (int64, error) {
	n, ok := strictInt64(obj[key])
	if !ok || n <= 0 {
		return 0, newError(ErrCodeInvalidHostState, key+" must be a positive integer", nil)
	}
	return n, nil
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
