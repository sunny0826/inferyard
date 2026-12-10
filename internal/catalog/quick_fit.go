package catalog

// ClassifyArtifactFit classifies a standalone artifact byte size against an extracted
// HardwareProfile using the exact same memory estimate and headroom tiers as fit.py.
// Returns empty FitTier when artifact size or host memory capacity is unavailable.
func ClassifyArtifactFit(hw HardwareProfile, sizeBytes int64) FitTier {
	if sizeBytes <= 0 || (hw.VRAMBytes <= 0 && hw.RAMTotalBytes <= 0) {
		return ""
	}
	estMem := EstimateMemoryBytes(sizeBytes)
	if hw.Backend == "cpu" || hw.VRAMBytes <= 0 {
		if hw.RAMTotalBytes < estMem {
			return FitIncompatible
		}
		tier, _ := scoreCPUHeadroomTier(hw.RAMTotalBytes, estMem)
		return tier
	}
	if hw.RAMTotalBytes > 0 && hw.RAMTotalBytes < estMem {
		return FitIncompatible
	}
	if tier, _ := scoreGPUHeadroomTier(hw.VRAMBytes, estMem); tier != FitIncompatible {
		return tier
	}
	if hw.Backend != "metal" && hw.RAMTotalBytes >= estMem {
		return FitHybrid
	}
	return FitIncompatible
}
