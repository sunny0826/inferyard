//go:build ui_debug && !release

package pages

import "testing"

func TestPreviewClockScaleParsingAndClamping(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
	}{
		{"", 1.0},
		{"invalid", 1.0},
		{"NaN", 1.0},
		{"-5", 1.0},
		{"0.5", 1.0},
		{"1", 1.0},
		{"4", 4.0},
		{"20", 20.0},
		{"999", 20.0},
	}
	for _, tc := range cases {
		t.Setenv("INFERYARD_DEBUG_CLOCK_SCALE", tc.raw)
		if got := previewClockScale(); got != tc.want {
			t.Errorf("previewClockScale(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
