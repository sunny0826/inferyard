//go:build !darwin

package core

func probeServerPortIdleNative(_ int, _ []int) (ExternalConnProbe, bool) {
	return ExternalConnProbe{}, false
}

func sampleProcessTreeRSSNativeGB(_ []int) (*float64, bool) {
	return nil, false
}
