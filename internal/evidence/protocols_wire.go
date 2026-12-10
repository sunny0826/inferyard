package evidence

import (
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
)

// GenerationDecoder strictly decodes lab-patched or native OpenAI generation wire bytes.
type GenerationDecoder struct {
	requestID     string
	instanceID    string
	streaming     bool
	openAI        bool
	tSendNS       int64
	lastNS        int64
	finished      bool
	complete      bool
	seenDone      bool
	rawTotal      int
	frameBytes    int
	buffer        []byte
	utf8Pending   []byte
	pending       string
	frameData     []string
	finishReason  string
	content       strings.Builder
	reasoning     strings.Builder
	usage         map[string]int64
	tFirstContent *int64
	tFirstAnswer  *int64
	tTerminal     *int64
}

// NewGenerationDecoder constructs a strict lab or OpenAI generation wire decoder.
func NewGenerationDecoder(requestID, instanceID string, streaming bool, tSendNS int64, openAI bool) (*GenerationDecoder, error) {
	if !isHex(requestID, 32) || !isHex(instanceID, 32) {
		return nil, &LabProtocolError{Reason: "lab_generation_id"}
	}
	if tSendNS < 0 {
		return nil, &LabProtocolError{Reason: "lab_generation_time"}
	}
	return &GenerationDecoder{
		requestID:  requestID,
		instanceID: instanceID,
		streaming:  streaming,
		openAI:     openAI,
		tSendNS:    tSendNS,
		lastNS:     tSendNS,
		usage:      map[string]int64{},
	}, nil
}

func (d *GenerationDecoder) checkTime(observedNS int64) error {
	if observedNS < 0 || observedNS < d.lastNS {
		return &LabProtocolError{Reason: "lab_generation_time"}
	}
	d.lastNS = observedNS
	return nil
}

func decodeIncrementalUTF8(carry, incoming []byte, final bool) (string, []byte, error) {
	buf := append(carry, incoming...)
	var out strings.Builder
	i := 0
	for i < len(buf) {
		if buf[i] < utf8.RuneSelf {
			out.WriteByte(buf[i])
			i++
			continue
		}
		if !utf8.FullRune(buf[i:]) {
			if final {
				return "", nil, &LabProtocolError{Reason: "lab_generation_utf8"}
			}
			return out.String(), append([]byte(nil), buf[i:]...), nil
		}
		r, sz := utf8.DecodeRune(buf[i:])
		if r == utf8.RuneError && sz == 1 {
			return "", nil, &LabProtocolError{Reason: "lab_generation_utf8"}
		}
		out.WriteRune(r)
		i += sz
	}
	return out.String(), nil, nil
}

// Feed appends raw wire bytes observed at observedNS.
func (d *GenerationDecoder) Feed(raw []byte, observedNS int64) error {
	if d.finished {
		return &LabProtocolError{Reason: "lab_generation_state"}
	}
	if err := d.checkTime(observedNS); err != nil {
		return err
	}
	d.rawTotal += len(raw)
	if d.rawTotal > maxGenerationWireBytes {
		return &LabProtocolError{Reason: "lab_generation_size"}
	}
	if !d.streaming {
		d.buffer = append(d.buffer, raw...)
		return nil
	}
	decoded, carry, err := decodeIncrementalUTF8(d.utf8Pending, raw, false)
	if err != nil {
		return err
	}
	d.utf8Pending = carry
	d.pending += decoded
	for {
		idx := strings.IndexByte(d.pending, '\n')
		if idx < 0 {
			break
		}
		line := d.pending[:idx]
		d.pending = d.pending[idx+1:]
		d.frameBytes += len(line) + 1
		if d.frameBytes > maxSSEFrameBytes {
			return &LabProtocolError{Reason: "lab_generation_size"}
		}
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			if err := d.dispatchFrame(observedNS); err != nil {
				return err
			}
		} else if strings.HasPrefix(line, ":") {
			continue
		} else if strings.HasPrefix(line, "data:") {
			d.frameData = append(d.frameData, strings.TrimPrefix(line[5:], " "))
		} else {
			return &LabProtocolError{Reason: "lab_generation_frame"}
		}
	}
	if d.frameBytes+len(d.pending)+len(d.utf8Pending) > maxSSEFrameBytes {
		return &LabProtocolError{Reason: "lab_generation_size"}
	}
	return nil
}

// Finish finalizes decoding at observedNS and returns the reconstructed response map.
func (d *GenerationDecoder) Finish(observedNS int64) (map[string]any, error) {
	if d.finished {
		return nil, &LabProtocolError{Reason: "lab_generation_state"}
	}
	if err := d.checkTime(observedNS); err != nil {
		return nil, err
	}
	d.finished = true
	if d.streaming {
		decoded, _, err := decodeIncrementalUTF8(d.utf8Pending, nil, true)
		if err != nil {
			return nil, err
		}
		d.utf8Pending = nil
		d.pending += decoded
		if d.pending != "" || len(d.frameData) > 0 {
			return nil, &LabProtocolError{Reason: "lab_generation_truncated"}
		}
		if !d.seenDone {
			return nil, &LabProtocolError{Reason: "lab_generation_done"}
		}
		if d.finishReason == "" {
			return nil, &LabProtocolError{Reason: "lab_generation_finish_reason"}
		}
	} else {
		if err := d.finishNonStreaming(observedNS); err != nil {
			return nil, err
		}
	}
	d.complete = true
	return d.result(), nil
}

func (d *GenerationDecoder) finishNonStreaming(observedNS int64) error {
	if !utf8.Valid(d.buffer) || len(d.buffer) > maxGenerationWireBytes {
		return &LabProtocolError{Reason: "lab_generation_utf8"}
	}
	parsed, err := canonicaljson.ParseStrict(d.buffer)
	if err != nil {
		return &LabProtocolError{Reason: "lab_generation_json"}
	}
	payload, ok := asMap(parsed)
	if !ok {
		return &LabProtocolError{Reason: "lab_generation_json"}
	}
	if payload["error"] != nil {
		return &LabProtocolError{Reason: "lab_generation_error_frame"}
	}
	if err := d.checkIDs(payload); err != nil {
		return err
	}
	choices, ok := asSlice(payload["choices"])
	if !ok || len(choices) != 1 {
		return &LabProtocolError{Reason: "lab_generation_choices"}
	}
	choice, ok := asMap(choices[0])
	if !ok {
		return &LabProtocolError{Reason: "lab_generation_choices"}
	}
	if idx, iOk := asInt64(choice["index"]); !iOk || idx != 0 {
		return &LabProtocolError{Reason: "lab_generation_choices"}
	}
	msg, ok := asMap(choice["message"])
	if !ok {
		return &LabProtocolError{Reason: "lab_generation_delta"}
	}
	if err := d.acceptMessage(msg, observedNS); err != nil {
		return err
	}
	fr, _ := choice["finish_reason"].(string)
	if fr != "stop" && fr != "length" {
		return &LabProtocolError{Reason: "lab_generation_finish_reason"}
	}
	d.finishReason = fr
	if payload["usage"] != nil {
		u, ok := asMap(payload["usage"])
		if !ok {
			return &LabProtocolError{Reason: "lab_generation_usage"}
		}
		if err := d.mergeUsage(u); err != nil {
			return err
		}
	}
	t := observedNS
	d.tTerminal = &t
	return nil
}
