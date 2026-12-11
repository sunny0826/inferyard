package platforms

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

func findServiceAndEndpoint(services []map[string]any, pid int, targetURL string) (map[string]any, map[string]any) {
	for _, svc := range services {
		gotPID, ok := strictInt(svc["pid"])
		if !ok || int(gotPID) != pid {
			continue
		}
		for _, ep := range asMapSlice(svc["endpoints"]) {
			if asString(ep["url"]) == targetURL {
				return svc, ep
			}
		}
	}
	return nil, nil
}

func TestServiceDiscoveryRealLocalServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"service":"strata","loaded":true,"max_context":16384}`))
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"discover-model-a"},{"id":"discover-model-b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	goExec, err := DiscoverServices(context.Background())
	if err != nil {
		t.Fatalf("DiscoverServices failed: %v", err)
	}
	if goExec.ExitCode != 0 && goExec.ExitCode != 3 {
		t.Fatalf("unexpected exit code %d: %+v", goExec.ExitCode, goExec)
	}
	for _, lim := range goExec.Limitations {
		if !validDiscoveryLimitation(lim) {
			t.Fatalf("emitted unknown limitation %q", lim)
		}
	}

	goDetails := normalizeViaJSON(t, goExec.Details).(map[string]any)
	myPID := os.Getpid()
	goSvc, goEp := findServiceAndEndpoint(asMapSlice(goDetails["services"]), myPID, srv.URL)
	if goSvc == nil || goEp == nil {
		t.Fatalf("DiscoverServices did not find pid=%d url=%s", myPID, srv.URL)
	}
	if asString(goSvc["process_name"]) == "" {
		t.Errorf("expected non-empty process_name: %#v", goSvc)
	}
	if ticks, ok := strictInt(goSvc["process_start_ticks"]); !ok || ticks <= 0 {
		t.Errorf("expected positive process_start_ticks: %#v", goSvc["process_start_ticks"])
	}
	gotModels := asStringSlice(goEp["models"])
	wantModels := []string{"discover-model-a", "discover-model-b"}
	if !reflect.DeepEqual(gotModels, wantModels) {
		t.Errorf("discovered models = %v, want %v", gotModels, wantModels)
	}
}
