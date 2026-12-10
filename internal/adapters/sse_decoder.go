package adapters

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// ErrInvalidUTF8 indicates malformed or truncated UTF-8 wire bytes.
var ErrInvalidUTF8 = errors.New("invalid utf-8 sequence")

// IncrementalUTF8Decoder strictly decodes chunked UTF-8 byte streams, matching
// Python codecs.getincrementaldecoder("utf-8")("strict").
type IncrementalUTF8Decoder struct {
	carry []byte
}

// PendingLen returns the number of buffered incomplete UTF-8 lead/continuation bytes.
func (d *IncrementalUTF8Decoder) PendingLen() int {
	return len(d.carry)
}

// Decode appends raw bytes and returns all complete valid UTF-8 characters.
// When final is true, any trailing incomplete multibyte sequence returns ErrInvalidUTF8.
func (d *IncrementalUTF8Decoder) Decode(raw []byte, final bool) (string, error) {
	if len(d.carry) == 0 && len(raw) == 0 {
		return "", nil
	}
	var buf []byte
	if len(d.carry) > 0 {
		buf = make([]byte, len(d.carry)+len(raw))
		copy(buf, d.carry)
		copy(buf[len(d.carry):], raw)
		d.carry = nil
	} else {
		buf = raw
	}
	var out strings.Builder
	out.Grow(len(buf))
	i := 0
	for i < len(buf) {
		if buf[i] < utf8.RuneSelf {
			out.WriteByte(buf[i])
			i++
			continue
		}
		if !utf8.FullRune(buf[i:]) {
			if final {
				return "", ErrInvalidUTF8
			}
			d.carry = append([]byte(nil), buf[i:]...)
			return out.String(), nil
		}
		r, sz := utf8.DecodeRune(buf[i:])
		if r == utf8.RuneError && sz == 1 {
			return "", ErrInvalidUTF8
		}
		out.WriteRune(r)
		i += sz
	}
	return out.String(), nil
}

// SSEDecoderOptions configures SSEDecoder limits, allowed fields, and error mapping.
type SSEDecoderOptions struct {
	MaxBufferBytes     int
	ErrorFactory       func(reason string) error
	TooLargeReason     string
	IncompleteReason   string
	InvalidFieldReason string
	AllowedPrefixes    []string
	UTF8Reason         string
}

// SSEDecoder incrementally decodes strict-UTF-8 Server-Sent Events data frames
// with an 8 MiB default buffer cap, matching adapters/http_stream.py:SSEDecoder.
type SSEDecoder struct {
	utf8         IncrementalUTF8Decoder
	buffer       string
	data         []string
	dataLen      int
	maxBytes     int
	errFactory   func(string) error
	tooLarge     string
	incomplete   string
	invalidField string
	allowed      []string
	utf8Reason   string
}

// NewSSEDecoder constructs an SSEDecoder with defaults matching http_stream.py:SSEDecoder.
func NewSSEDecoder(opts SSEDecoderOptions) *SSEDecoder {
	maxBytes := opts.MaxBufferBytes
	if maxBytes <= 0 {
		maxBytes = MaxResponseBytes
	}
	factory := opts.ErrorFactory
	if factory == nil {
		factory = func(reason string) error { return &ProtocolError{Reason: reason} }
	}
	tooLarge := opts.TooLargeReason
	if tooLarge == "" {
		tooLarge = "sse_event_too_large"
	}
	incomplete := opts.IncompleteReason
	if incomplete == "" {
		incomplete = "incomplete_sse_event"
	}
	return &SSEDecoder{
		maxBytes:     maxBytes,
		errFactory:   factory,
		tooLarge:     tooLarge,
		incomplete:   incomplete,
		invalidField: opts.InvalidFieldReason,
		allowed:      append([]string(nil), opts.AllowedPrefixes...),
		utf8Reason:   opts.UTF8Reason,
	}
}

func (d *SSEDecoder) decode(raw []byte, final bool) (string, error) {
	s, err := d.utf8.Decode(raw, final)
	if err != nil {
		if d.utf8Reason != "" {
			return "", d.errFactory(d.utf8Reason)
		}
		return "", err
	}
	return s, nil
}

// Feed ingests raw wire bytes and returns every complete SSE event payload delimited by blank lines.
func (d *SSEDecoder) Feed(raw []byte) ([]string, error) {
	decoded, err := d.decode(raw, false)
	if err != nil {
		return nil, err
	}
	d.buffer += decoded
	if len(d.buffer)+d.dataLen > d.maxBytes {
		return nil, d.errFactory(d.tooLarge)
	}
	var events []string
	for {
		idx := strings.IndexByte(d.buffer, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSuffix(d.buffer[:idx], "\r")
		d.buffer = d.buffer[idx+1:]
		if line == "" {
			if len(d.data) > 0 {
				events = append(events, strings.Join(d.data, "\n"))
				d.data = d.data[:0]
				d.dataLen = 0
			}
		} else if strings.HasPrefix(line, "data:") {
			val := strings.TrimPrefix(line[5:], " ")
			d.data = append(d.data, val)
			d.dataLen += len(val)
		} else if d.invalidField != "" && !hasAnyPrefix(line, d.allowed) {
			return nil, d.errFactory(d.invalidField)
		}
	}
	return events, nil
}

// Finish flushes incremental UTF-8 state and rejects any trailing incomplete frame or UTF-8 sequence.
func (d *SSEDecoder) Finish() error {
	tail, err := d.decode(nil, true)
	if err != nil {
		return err
	}
	d.buffer += tail
	if d.buffer != "" || len(d.data) > 0 {
		return d.errFactory(d.incomplete)
	}
	return nil
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
