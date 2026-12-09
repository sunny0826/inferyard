package remotenode

import "testing"

func TestServicePortStartEnvOverride(t *testing.T) {
	t.Setenv("INFERYARD_SERVICE_PORT_START", "")
	if got := servicePortStart(); got != defaultServicePortStart {
		t.Fatalf("default servicePortStart() = %d, want %d", got, defaultServicePortStart)
	}

	t.Setenv("INFERYARD_SERVICE_PORT_START", "52300")
	if got := servicePortStart(); got != 52300 {
		t.Fatalf("overridden servicePortStart() = %d, want 52300", got)
	}

	for _, bad := range []string{"0", "80", "1023", "65536", "not-a-port"} {
		t.Setenv("INFERYARD_SERVICE_PORT_START", bad)
		if got := servicePortStart(); got != defaultServicePortStart {
			t.Fatalf("invalid INFERYARD_SERVICE_PORT_START=%q gave %d, want %d", bad, got, defaultServicePortStart)
		}
	}
}
