package hostlock

import (
	"strings"
	"testing"
)

const testScopeSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestParseStateStrictSchema(t *testing.T) {
	validCases := []struct {
		name  string
		raw   string
		dirty bool
	}{
		{"minimal_clean", `{"schema_version":1,"dirty":false}`, false},
		{"legacy_migration_stripped", `{"schema_version":1,"dirty":false,"migration":{"from":0}}`, false},
		{
			"full_dirty",
			`{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":42,"process_start_ticks":99,"request_id":"req-1"}`,
			true,
		},
		{
			"full_clean_retaining_7_fields",
			`{"schema_version":1,"dirty":false,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":42,"process_start_ticks":99,"request_id":"req-1"}`,
			false,
		},
	}
	for _, tc := range validCases {
		st, err := ParseState([]byte(tc.raw))
		if err != nil || st.Dirty != tc.dirty {
			t.Fatalf("%s: ParseState got (%+v, %v)", tc.name, st, err)
		}
	}

	invalidCases := map[string]string{
		"not_object":          `[]`,
		"duplicate_key":       `{"schema_version":1,"schema_version":1,"dirty":false}`,
		"trailing_token":      `{"schema_version":1,"dirty":false}{}`,
		"schema_version_2":    `{"schema_version":2,"dirty":false}`,
		"schema_version_flt":  `{"schema_version":1.0,"dirty":false}`,
		"schema_version_bool": `{"schema_version":true,"dirty":false}`,
		"dirty_string":        `{"schema_version":1,"dirty":"false"}`,
		"dirty_missing":       `{"schema_version":1}`,
		"dirty_partial_4":     `{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1"}`,
		"clean_partial_4":     `{"schema_version":1,"dirty":false,"dirty_token":"tok","run_id":"r1"}`,
		"missing_request_id":  `{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":42,"process_start_ticks":99}`,
		"empty_endpoint":      `{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"","server_pid":42,"process_start_ticks":99,"request_id":"req-1"}`,
		"zero_server_pid":     `{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":0,"process_start_ticks":99,"request_id":"req-1"}`,
		"float_start_ticks":   `{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":42,"process_start_ticks":99.0,"request_id":"req-1"}`,
		"bool_server_pid":     `{"schema_version":1,"dirty":true,"dirty_token":"tok","run_id":"r1","kind":"run","endpoint":"http://127.0.0.1:8080","server_pid":true,"process_start_ticks":99,"request_id":"req-1"}`,
	}
	for name, raw := range invalidCases {
		if _, err := ParseState([]byte(raw)); !IsCode(err, ErrCodeInvalidHostState) {
			t.Fatalf("%s: expected invalid_host_state, got %v", name, err)
		}
	}
}

func TestParseStateLocalServiceValidation(t *testing.T) {
	valid := `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"` + testScopeSHA + `","service":{"pid":10,"start_ticks":20,"workers":[{"pid":11,"start_ticks":21}]}}}`
	st, err := ParseState([]byte(valid))
	if err != nil || st.LocalService == nil || len(st.LocalService.Service.Workers) != 1 {
		t.Fatalf("valid local_service failed: (%+v, %v)", st, err)
	}

	validEmpty := `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"` + testScopeSHA + `","service":{"pid":10,"start_ticks":20,"workers":[]}}}`
	if st, err := ParseState([]byte(validEmpty)); err != nil || st.LocalService == nil || st.LocalService.Service.Workers == nil {
		t.Fatalf("empty workers list should be valid non-nil slice: (%+v, %v)", st, err)
	}

	invalid := map[string]string{
		"null_local_service": `{"schema_version":1,"dirty":false,"local_service":null}`,
		"bad_definition":     `{"schema_version":1,"dirty":false,"local_service":{"definition":"other.v1","scope_sha256":"` + testScopeSHA + `","service":{"pid":10,"start_ticks":20,"workers":[]}}}`,
		"uppercase_sha":      `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"` + strings.ToUpper(testScopeSHA) + `","service":{"pid":10,"start_ticks":20,"workers":[]}}}`,
		"short_sha":          `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"abcd","service":{"pid":10,"start_ticks":20,"workers":[]}}}`,
		"null_workers":       `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"` + testScopeSHA + `","service":{"pid":10,"start_ticks":20,"workers":null}}}`,
		"zero_service_pid":   `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"` + testScopeSHA + `","service":{"pid":0,"start_ticks":20,"workers":[]}}}`,
		"zero_worker_ticks":  `{"schema_version":1,"dirty":false,"local_service":{"definition":"local-host-service.v1","scope_sha256":"` + testScopeSHA + `","service":{"pid":10,"start_ticks":20,"workers":[{"pid":11,"start_ticks":0}]}}}`,
	}
	for name, raw := range invalid {
		if _, err := ParseState([]byte(raw)); !IsCode(err, ErrCodeInvalidHostState) {
			t.Fatalf("%s: expected invalid_host_state, got %v", name, err)
		}
	}
}
