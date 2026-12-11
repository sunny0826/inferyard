package community

import "testing"

func TestDescribeModel(t *testing.T) {
	cases := []struct {
		name       string
		candidates []string
		want       modelDescription
	}{
		{
			name:       "strata tier directory keeps parent model name",
			candidates: []string{"/Users/me/models/Qwen4-35B-A3B/Balanced", "Balanced"},
			want:       modelDescription{title: "Qwen4-35B-A3B Balanced"},
		},
		{
			name:       "gguf file name with dotted version and quantization",
			candidates: []string{`C:\models\Qwen3.5-9B-UD-Q4_K_XL.gguf`, "Qwen3.5 9B"},
			want:       modelDescription{title: "Qwen3.5-9B-UD-Q4_K_XL", quantization: "UD-Q4_K_XL"},
		},
		{
			name:       "hugging face repo provides publisher",
			candidates: []string{"local", "mlx-community/Qwen3-14B-4bit"},
			want:       modelDescription{title: "Qwen3-14B-4bit", quantization: "4bit", publisher: "mlx-community"},
		},
		{
			name:       "no usable candidates",
			candidates: []string{"", "local"},
			want:       modelDescription{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeModel(tc.candidates); got != tc.want {
				t.Fatalf("describeModel(%q) = %+v, want %+v", tc.candidates, got, tc.want)
			}
		})
	}
}
