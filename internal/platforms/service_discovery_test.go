package platforms

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func assertDiscoveryEndpointInvariant(t *testing.T, ep map[string]any) {
	t.Helper()
	reason := asString(ep["reason"])
	if ep["models"] == nil {
		if !strings.HasPrefix(reason, "models_") {
			t.Fatalf("invariant violated: models=nil requires models_* reason, got %#v", ep)
		}
		return
	}
	list, ok := ep["models"].([]string)
	if !ok || len(list) == 0 {
		t.Fatalf("invariant violated: non-nil models must be non-empty []string, got %#v", ep)
	}
	if ep["reason"] != nil && !strings.HasPrefix(reason, "health_") {
		t.Fatalf("invariant violated: non-nil models requires nil or health_* reason, got %#v", ep)
	}
}

func runProbeAgainst(t *testing.T, timeout time.Duration, h http.HandlerFunc) map[string]any {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	client, cleanup := newDiscoveryHTTPClient()
	defer cleanup()
	if timeout > 0 {
		client.Timeout = timeout
	}
	ep, err := probeEndpoint(context.Background(), client, srv.URL, false)
	if err != nil {
		t.Fatalf("probeEndpoint: %v", err)
	}
	assertDiscoveryEndpointInvariant(t, ep)
	return ep
}

func TestServiceDiscoveryLiveLocalServer(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"service":"strata","loaded":true,"max_context":32768}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen3-8b"},{"id":"qwen3-8b"},{"id":"gemma-4b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := DiscoverServices(context.Background())
	if err != nil {
		t.Fatalf("DiscoverServices: %v", err)
	}
	if (res.ExitCode != 0 && res.ExitCode != 3) || res.Limitations == nil {
		t.Fatalf("unexpected envelope: %+v", res)
	}
	if (res.ExitCode == 0) != (res.Status == "discovered" && res.Completeness == "complete" && len(res.Limitations) == 0) {
		t.Fatalf("envelope status mismatch: %+v", res)
	}
	if got, _ := strictInt(res.Details["model_requests_sent"]); got != 0 {
		t.Fatalf("model_requests_sent=%v, want 0", res.Details["model_requests_sent"])
	}

	myPID := os.Getpid()
	var myEp map[string]any
	for _, svc := range asMapSlice(res.Details["services"]) {
		if _, leaked := svc["executable"]; leaked {
			t.Fatalf("executable leaked: %#v", svc)
		}
		if pid, _ := strictInt(svc["pid"]); int(pid) != myPID {
			continue
		}
		if ticks, ok := strictInt(svc["process_start_ticks"]); !ok || ticks <= 0 || strings.TrimSpace(asString(svc["process_name"])) == "" {
			t.Fatalf("invalid process identity: %#v", svc)
		}
		for _, ep := range asMapSlice(svc["endpoints"]) {
			assertDiscoveryEndpointInvariant(t, ep)
			if asString(ep["url"]) == srv.URL {
				myEp = ep
			}
		}
	}
	if myEp == nil {
		t.Fatalf("live server %s for pid %d not discovered", srv.URL, myPID)
	}
	if asString(myEp["health"]) != "2xx" || myEp["loaded"] != true || myEp["max_context"] != int64(32768) ||
		!reflect.DeepEqual(myEp["models"], []string{"qwen3-8b", "gemma-4b"}) ||
		myEp["reason"] != nil || myEp["ambiguous_listener"] != false {
		t.Fatalf("unexpected live endpoint: %#v", myEp)
	}
	if _, hasFam := myEp["engine_family"]; hasFam {
		t.Fatalf("engine_family must not be inferred: %#v", myEp)
	}
	mu.Lock()
	for _, p := range paths {
		if p != "/health" && p != "/v1/models" {
			t.Fatalf("unexpected probe path %q", p)
		}
	}
	mu.Unlock()

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	interrupted, cErr := DiscoverServices(cctx)
	if !errors.Is(cErr, context.Canceled) || interrupted.ExitCode != 130 ||
		interrupted.Status != "interrupted" || interrupted.Completeness != "incomplete" ||
		!reflect.DeepEqual(interrupted.Limitations, []string{"cancelled"}) || interrupted.Details != nil {
		t.Fatalf("unexpected interrupted result: %+v err=%v", interrupted, cErr)
	}
}

func TestDiscoveryProbeVariantsAndInvariants(t *testing.T) {
	t.Run("redirect_and_status_codes", func(t *testing.T) {
		redirectHit := false
		ep := runProbeAgainst(t, 0, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/health":
				w.WriteHeader(http.StatusNotFound)
			case "/v1/models":
				http.Redirect(w, r, "/redirected", http.StatusFound)
			case "/redirected":
				redirectHit = true
				_, _ = w.Write([]byte(`{"data":[{"id":"bad"}]}`))
			}
		})
		if redirectHit || asString(ep["health"]) != "4xx" || ep["models"] != nil || asString(ep["reason"]) != "models_http_3xx" {
			t.Fatalf("redirect failed: hit=%v ep=%#v", redirectHit, ep)
		}
		for _, tc := range []struct {
			hCode, mCode int
			wantH, wantR string
		}{{500, 500, "5xx", "models_http_5xx"}, {200, 404, "2xx", "models_http_4xx"}} {
			got := runProbeAgainst(t, 0, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					w.WriteHeader(tc.hCode)
					return
				}
				w.WriteHeader(tc.mCode)
			})
			if asString(got["health"]) != tc.wantH || asString(got["reason"]) != tc.wantR || got["models"] != nil {
				t.Fatalf("status %d/%d got %#v", tc.hCode, tc.mCode, got)
			}
		}
	})

	t.Run("timeout_precedence", func(t *testing.T) {
		ep := runProbeAgainst(t, 60*time.Millisecond, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				time.Sleep(200 * time.Millisecond)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"ok-model"}]}`))
		})
		if ep["health"] != nil || !reflect.DeepEqual(ep["models"], []string{"ok-model"}) || asString(ep["reason"]) != "health_timeout" {
			t.Fatalf("slow-health got %#v", ep)
		}
		ep2 := runProbeAgainst(t, 60*time.Millisecond, func(http.ResponseWriter, *http.Request) {
			time.Sleep(200 * time.Millisecond)
		})
		if ep2["health"] != nil || ep2["models"] != nil || asString(ep2["reason"]) != "models_timeout" {
			t.Fatalf("slow-both got %#v", ep2)
		}
	})

	t.Run("oversize_and_payload_validation", func(t *testing.T) {
		padJSON := func(prefix, ch string, total int) []byte {
			b := append([]byte(prefix), bytes.Repeat([]byte(ch), total-len(prefix)-2)...)
			return append(b, []byte(`"}`)...)
		}
		exactH := padJSON(`{"loaded":true,"p":"`, "a", discoveryHealthMaxBytes)
		overH := padJSON(`{"loaded":true,"p":"`, "a", discoveryHealthMaxBytes+1)
		exactM := padJSON(`{"data":[{"id":"m1"}],"p":"`, "b", discoveryModelsMaxBytes)
		overM := padJSON(`{"data":[{"id":"m1"}],"p":"`, "b", discoveryModelsMaxBytes+1)

		for _, tc := range []struct {
			name, wantReason string
			hBody, mBody     []byte
			wantModels       []string
			wantLoaded       any
		}{
			{"exact_limits", "", exactH, exactM, []string{"m1"}, true},
			{"oversize_health", "", overH, []byte(`{"data":[{"id":"m1"}]}`), []string{"m1"}, nil},
			{"oversize_models", "models_response_too_large", []byte(`{"loaded":false,"max_context":0}`), overM, nil, false},
			{"empty_data", "models_empty", []byte(`{}`), []byte(`{"data":[]}`), nil, nil},
			{"invalid_json", "models_invalid_response", []byte(`bad`), []byte(`{bad`), nil, nil},
			{"duplicate_key", "models_invalid_response", []byte(`{}`), []byte(`{"data":[{"id":"a"}],"data":[{"id":"b"}]}`), nil, nil},
			{"non_string_id", "models_invalid_response", []byte(`{}`), []byte(`{"data":[{"id":123}]}`), nil, nil},
			{"blank_id", "models_invalid_response", []byte(`{}`), []byte(`{"data":[{"id":"  "}]}`), nil, nil},
			{"invalid_utf8", "models_invalid_response", []byte{0xff}, []byte{0xff}, nil, nil},
		} {
			ep := runProbeAgainst(t, 0, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					_, _ = w.Write(tc.hBody)
					return
				}
				_, _ = w.Write(tc.mBody)
			})
			if (tc.wantModels == nil) != (ep["models"] == nil) ||
				(tc.wantModels != nil && !reflect.DeepEqual(ep["models"], tc.wantModels)) ||
				asString(ep["reason"]) != tc.wantReason {
				t.Fatalf("%s: got %#v", tc.name, ep)
			}
			if tc.wantLoaded != nil && (ep["loaded"] != tc.wantLoaded || ep["max_context"] != nil) {
				t.Fatalf("%s: health meta got %#v", tc.name, ep)
			}
		}
	})

	t.Run("ignores_proxy_env", func(t *testing.T) {
		for _, k := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY"} {
			t.Setenv(k, "http://127.0.0.1:1")
		}
		t.Setenv("NO_PROXY", "")
		t.Setenv("no_proxy", "")
		ep := runProbeAgainst(t, 0, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"direct-model"}]}`))
		})
		if !reflect.DeepEqual(ep["models"], []string{"direct-model"}) || ep["reason"] != nil {
			t.Fatalf("proxy env interfered: %#v", ep)
		}
	})
}

func TestServiceDiscoveryMagpieAndAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name, exe string
		want      bool
	}{
		{"magpie", "", true},
		{"Magpie", "", true},
		{"magpie.exe", "", true},
		{"Magpie.EXE", "", true},
		{"magpie-bun", "", true},
		{"magpie-bun.exe", "", true},
		{"magpie_helper", "", true},
		{"Magpie Helper", "", true},
		{"bun", "/Applications/magpie.app/Contents/Resources/bun", true},
		{"bun", "/Users/dev/.cache/magpie/bun/1.4.5/bun", true},
		{"node", "/Users/dev/Library/Application Support/Magpie/host/node", true},
		{"bun.exe", `C:\Users\dev\.cache\magpie\bun\1.4.5\bun.exe`, true},
		{"llama-server", "/Users/magpie/bin/llama-server", false},
		{"ollama", "/opt/homebrew/bin/ollama", false},
		{"LM Studio", "/Applications/LM Studio.app/Contents/MacOS/LM Studio", false},
		{"", "", false},
	} {
		if got := isExcludedLocalService(tc.name, tc.exe); got != tc.want {
			t.Errorf("isExcludedLocalService(%q, %q) = %v, want %v", tc.name, tc.exe, got, tc.want)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"local-model"}]}`))
	}))
	defer srv.Close()
	_, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	res, err := discoverServicesWith(context.Background(), func(context.Context) ([]listenerProcess, map[string]struct{}, error) {
		return []listenerProcess{
			buildListenerProcess(10, "magpie", 100, []listenerEndpoint{{Host: "127.0.0.1", Port: port}}, "/Applications/magpie.app/Contents/MacOS/magpie"),
			buildListenerProcess(20, "llama-server", 200, []listenerEndpoint{{Host: "127.0.0.1", Port: port}}, "/Users/magpie/bin/llama-server"),
		}, nil, nil
	}, newDiscoveryHTTPClient)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("discoverServicesWith: res=%+v err=%v", res, err)
	}
	svcs := asMapSlice(res.Details["services"])
	if len(svcs) != 1 || svcs[0]["pid"] != 20 || asMapSlice(svcs[0]["endpoints"])[0]["ambiguous_listener"] != true {
		t.Fatalf("expected llama-server pid 20 ambiguous=true, got %#v", svcs)
	}
	if _, leaked := svcs[0]["executable"]; leaked {
		t.Fatalf("executable leaked: %#v", svcs[0])
	}

	onlyMagpie, err := discoverServicesWith(context.Background(), func(context.Context) ([]listenerProcess, map[string]struct{}, error) {
		return []listenerProcess{buildListenerProcess(10, "magpie", 100, []listenerEndpoint{{Host: "127.0.0.1", Port: 3425}}, "")}, nil, nil
	}, func() (*http.Client, func()) {
		t.Fatal("HTTP client must not be created when only Magpie listens")
		return nil, nil
	})
	if err != nil || onlyMagpie.ExitCode != 0 || len(asMapSlice(onlyMagpie.Details["services"])) != 0 {
		t.Fatalf("only-magpie failed: %+v err=%v", onlyMagpie, err)
	}

	errRes, err := discoverServicesWith(context.Background(), func(context.Context) ([]listenerProcess, map[string]struct{}, error) {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}, newDiscoveryHTTPClient)
	if err != nil || errRes.ExitCode != 4 || errRes.Status != "error" || errRes.Completeness != "incomplete" ||
		!reflect.DeepEqual(errRes.Limitations, []string{"listener_enumeration_failed"}) {
		t.Fatalf("error envelope failed: %+v err=%v", errRes, err)
	}
}

func TestProcNetTCPParsingAndLoopbackNormalization(t *testing.T) {
	for _, tc := range []struct {
		in, host string
		ok, err  bool
	}{
		{"0.0.0.0", "127.0.0.1", true, false},
		{"::", "::1", true, false},
		{"::ffff:0.0.0.0", "::1", true, false},
		{"127.0.0.1", "127.0.0.1", true, false},
		{"127.0.0.2", "127.0.0.2", true, false},
		{"::1", "::1", true, false},
		{"::ffff:127.0.0.1", "::ffff:127.0.0.1", true, false},
		{"::ffff:7f00:1", "::ffff:127.0.0.1", true, false},
		{"192.168.1.1", "", false, false},
		{"fe80::1", "", false, false},
		{"bad-ip", "", false, true},
	} {
		host, ok, err := loopbackHost(tc.in)
		if (err != nil) != tc.err || ok != tc.ok || host != tc.host {
			t.Errorf("loopbackHost(%q) = (%q, %v, %v), want (%q, %v, err=%v)", tc.in, host, ok, err, tc.host, tc.ok, tc.err)
		}
	}

	tcpRaw := []byte("  sl local rem st tx rx tr tm ret uid to inode\n" +
		"   0: 0100007F:0D61 00000000:0000 0A 0:0 0:0 0 1000 0 9001\n" +
		"   1: 00000000:1F90 00000000:0000 0A 0:0 0:0 0 1000 0 9002\n" +
		"   2: 0100007F:1F91 00000000:0000 01 0:0 0:0 0 1000 0 9003\n" +
		"   3: 0101A8C0:1F92 00000000:0000 0A 0:0 0:0 0 1000 0 9004\n")
	sockets, lims := map[string]listenerEndpoint{}, map[string]struct{}{}
	if !parseLinuxTCPTable(tcpRaw, false, sockets, lims) || len(lims) != 0 {
		t.Fatalf("parseLinuxTCPTable(tcp) failed: lims=%v", lims)
	}
	wantTCP := map[string]listenerEndpoint{"9001": {Host: "127.0.0.1", Port: 3425}, "9002": {Host: "127.0.0.1", Port: 8080}}
	if !reflect.DeepEqual(sockets, wantTCP) {
		t.Fatalf("tcp sockets=%#v want %#v", sockets, wantTCP)
	}

	tcp6Raw := []byte("  sl local rem st tx rx tr tm ret uid to inode\n" +
		"   0: 00000000000000000000000001000000:1F90 00000000000000000000000000000000:0000 0A 0:0 0:0 0 1000 0 9101\n" +
		"   1: 00000000000000000000000000000000:1F91 00000000000000000000000000000000:0000 0A 0:0 0:0 0 1000 0 9102\n" +
		"   2: 0000000000000000FFFF00000100007F:1F92 00000000000000000000000000000000:0000 0A 0:0 0:0 0 1000 0 9103\n" +
		"   3: 000080FE000000000000000001000000:1F93 00000000000000000000000000000000:0000 0A 0:0 0:0 0 1000 0 9104\n" +
		"   4: BADHEX:0000 0:0 0A 0:0 0:0 0 1000 0 9105\n")
	sockets6, lims6 := map[string]listenerEndpoint{}, map[string]struct{}{}
	if !parseLinuxTCPTable(tcp6Raw, true, sockets6, lims6) {
		t.Fatal("parseLinuxTCPTable(tcp6) returned false")
	}
	if _, ok := lims6["listener_table_incomplete"]; !ok {
		t.Fatalf("expected listener_table_incomplete, got %v", lims6)
	}
	wantTCP6 := map[string]listenerEndpoint{
		"9101": {Host: "::1", Port: 8080},
		"9102": {Host: "::1", Port: 8081},
		"9103": {Host: "::ffff:127.0.0.1", Port: 8082},
	}
	if !reflect.DeepEqual(sockets6, wantTCP6) {
		t.Fatalf("tcp6 sockets=%#v want %#v", sockets6, wantTCP6)
	}
}
