//go:build darwin

package platforms

import (
	"encoding/binary"
	"math"
	"sort"
	"strings"
	"time"
)

const smcDefaultLimit = 128

var macSensorLimitations = []string{
	"private_smc_abi",
	"sensor_key_not_core_identity",
	"no_cross_sensor_aggregation",
	"no_throttling_inference",
	"frequency_energy_not_collected",
}

// MacOSSensors reads identity-bound AppleSMC temperature sensors (macos-smc.v1).
type MacOSSensors struct {
	client  *smcClient
	sources []map[string]any
	issues  []map[string]any
	lost    map[string]bool
}

// NewMacOSSensors discovers AppleSMC Tp*/Tg* float32 temperature keys.
func NewMacOSSensors() *MacOSSensors {
	s := &MacOSSensors{
		sources: []map[string]any{},
		issues:  []map[string]any{},
		lost:    map[string]bool{},
	}
	client, err := openSMCClient()
	if err != nil {
		s.issues = append(s.issues, map[string]any{"reason": err.Error()})
		return s
	}
	s.client = client
	allKeys, err := client.keys(smcMaxKeyCount)
	if err != nil {
		s.issues = append(s.issues, map[string]any{"reason": err.Error()})
		return s
	}
	tempKeys := []string{}
	for _, k := range allKeys {
		if strings.HasPrefix(k, "Tp") || strings.HasPrefix(k, "Tg") {
			tempKeys = append(tempKeys, k)
		}
	}
	sort.Strings(tempKeys)
	if len(tempKeys) == 0 || len(tempKeys) > smcDefaultLimit {
		s.issues = append(s.issues, map[string]any{"reason": "smc_temperature_inventory_unavailable"})
		return s
	}
	for _, key := range tempKeys {
		meta, err := client.infoUnchecked(key)
		if err != nil {
			s.sources = []map[string]any{}
			s.issues = append(s.issues, map[string]any{"reason": err.Error()})
			return s
		}
		if meta.kind != "flt " || meta.size != 4 {
			s.issues = append(s.issues, map[string]any{"key": key, "reason": "smc_temperature_encoding_unknown"})
			continue
		}
		s.sources = append(s.sources, map[string]any{
			"source":      "AppleSMC:" + key,
			"metric_name": "temperature",
			"unit":        "celsius",
			"scale":       1,
			"semantics":   "smc_key_reported",
			"identity": map[string]any{
				"registry_entry_id": client.entryID,
				"key":               key,
				"size":              int64(meta.size),
				"type":              meta.kind,
				"attributes":        int64(meta.attributes),
			},
		})
	}
	if id, err := client.identity(); err != nil || id != client.entryID {
		s.sources = []map[string]any{}
		s.issues = append(s.issues, map[string]any{"reason": "source_changed"})
	}
	return s
}

// Close releases the underlying AppleSMC IOKit connection.
func (s *MacOSSensors) Close() {
	if s != nil && s.client != nil {
		s.client.close()
	}
}

// Metadata returns the sensor discovery metadata matching sensors_macos.py:MacSensors.metadata.
func (s *MacOSSensors) Metadata() map[string]any {
	missingMetrics := []string{"frequency"}
	if len(s.sources) == 0 {
		missingMetrics = append(missingMetrics, "temperature")
	}
	lims := append([]string(nil), macSensorLimitations...)
	return map[string]any{
		"sources":          s.sources,
		"discovery_issues": s.issues,
		"limitations":      lims,
		"missing_metrics":  missingMetrics,
	}
}

// Collect reads one sample per discovered AppleSMC sensor matching sensors_macos.py:MacSensors.collect.
func (s *MacOSSensors) Collect(phase any, requestID any) []map[string]any {
	samples := make([]map[string]any, 0, len(s.sources))
	batchOK := false
	if s.client != nil && len(s.sources) > 0 {
		if id, err := s.client.identity(); err == nil && id == s.client.entryID {
			batchOK = true
		}
	}
	for _, src := range s.sources {
		started := time.Now().UnixNano()
		ident := asMap(src["identity"])
		key := asString(ident["key"])
		var valAny any
		var reasonAny any
		if s.lost[key] || !batchOK || s.client == nil {
			reasonAny = "source_changed"
			s.lost[key] = true
		} else {
			meta, raw, err := s.client.readUnchecked(key)
			if err != nil {
				reasonAny = err.Error()
			} else if int64(meta.size) != asInt64Default(ident["size"], -1) ||
				meta.kind != asString(ident["type"]) ||
				int64(meta.attributes) != asInt64Default(ident["attributes"], -1) {
				reasonAny = "source_changed"
				s.lost[key] = true
			} else if len(raw) != 4 {
				reasonAny = "invalid_sensor_value"
			} else {
				f := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw)))
				if math.IsNaN(f) || math.IsInf(f, 0) || f < -273.15 || f > 200 {
					reasonAny = "invalid_sensor_value"
				} else {
					valAny = f
				}
			}
		}
		samples = append(samples, SensorSample(
			"macos-smc.v1", phase, requestID, "temperature", asString(src["source"]),
			"celsius", "smc_key_reported", valAny, valAny, reasonAny, started, time.Now().UnixNano(),
		))
	}
	if s.client != nil && batchOK && len(s.sources) > 0 {
		if id, err := s.client.identity(); err != nil || id != s.client.entryID {
			for i, src := range s.sources {
				key := asString(asMap(src["identity"])["key"])
				s.lost[key] = true
				samples[i]["raw_value"] = nil
				samples[i]["value"] = nil
				samples[i]["missing_reason"] = "source_changed"
			}
		}
	}
	return samples
}

// ReadMacOSSensors opens AppleSMC, captures metadata and one sample batch, and closes the handle.
func ReadMacOSSensors(phase any, requestID any) (map[string]any, []map[string]any) {
	sensors := NewMacOSSensors()
	defer sensors.Close()
	return sensors.Metadata(), sensors.Collect(phase, requestID)
}
