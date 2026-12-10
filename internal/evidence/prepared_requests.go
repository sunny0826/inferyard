package evidence

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
)

// PreparedRequestRecord represents one verified request body record.
type PreparedRequestRecord struct {
	RequestID  string
	Phase      string
	Ordinal    int64
	Body       map[string]any
	BodySHA256 string
}

type preparedEntry struct {
	offset     int64
	length     int64
	lineSHA256 string
	phase      string
	bodySHA256 string
	ordinal    int64
}

var preparedRequestKeys = map[string]bool{
	"schema_version": true, "evidence_layout_version": true,
	"run_id": true, "trial_id": true, "request_id": true,
	"ordinal": true, "phase": true, "body": true, "body_sha256": true,
}

func validateMessagesValue(v any) error {
	sl, ok := asSlice(v)
	if !ok || len(sl) < 1 {
		return &ContractError{Field: "messages", Reason: "too few items"}
	}
	for _, item := range sl {
		m, ok := asMap(item)
		if !ok || len(m) != 2 {
			return &ContractError{Field: "messages", Reason: "invalid message object"}
		}
		role, rOk := m["role"].(string)
		_, cOk := m["content"].(string)
		if !rOk || !cOk || (role != "system" && role != "user" && role != "assistant") {
			return &ContractError{Field: "messages", Reason: "invalid message fields"}
		}
	}
	return nil
}

func validatePreparedRequestRecord(rec map[string]any) (PreparedRequestRecord, error) {
	if rec == nil || len(rec) != len(preparedRequestKeys) {
		return PreparedRequestRecord{}, NewEvidenceError("invalid_prepared_request")
	}
	for k := range rec {
		if !preparedRequestKeys[k] {
			return PreparedRequestRecord{}, NewEvidenceError("invalid_prepared_request")
		}
	}
	sv, svOk := asInt64(rec["schema_version"])
	lv, lvOk := asInt64(rec["evidence_layout_version"])
	reqID, reqOk := rec["request_id"].(string)
	ordinal, ordOk := asPosInt(rec["ordinal"])
	phase, phOk := rec["phase"].(string)
	body, bodyOk := asMap(rec["body"])
	bodyHash, hashOk := rec["body_sha256"].(string)
	if !svOk || sv != SchemaVersion || !lvOk || lv != LayoutVersionV2 ||
		!isIdentifier(rec["run_id"]) || !isIdentifier(rec["trial_id"]) ||
		!reqOk || !isIdentifier(reqID) || !ordOk || !phOk ||
		(phase != "probe" && phase != "warmup" && phase != "formal") ||
		!bodyOk || !hashOk || !isHex(bodyHash, 64) {
		return PreparedRequestRecord{}, NewEvidenceError("invalid_prepared_request")
	}
	msgs, hasMsgs := body["messages"]
	if !hasMsgs || validateMessagesValue(msgs) != nil {
		return PreparedRequestRecord{}, NewEvidenceError("invalid_prepared_request")
	}
	gotHash, err := canonicaljson.Digest(body, true)
	if err != nil || gotHash != bodyHash {
		return PreparedRequestRecord{}, NewEvidenceError("invalid_prepared_request")
	}
	return PreparedRequestRecord{
		RequestID: reqID, Phase: phase, Ordinal: ordinal, Body: body, BodySHA256: bodyHash,
	}, nil
}

// PreparedRequests maintains a single-pass byte-range index over request-bodies.jsonl.
type PreparedRequests struct {
	evidence *TrialEvidence
	scanned  bool
	entries  map[string]preparedEntry
	order    []string
	tails    []string
	rows     map[string]PreparedRequestRecord
}

func newPreparedRequests(ev *TrialEvidence) *PreparedRequests {
	return &PreparedRequests{
		evidence: ev,
		rows:     map[string]PreparedRequestRecord{},
	}
}

// Scan reads request-bodies.jsonl once, validating schema, identity, monotonic ordinal, and digests.
func (p *PreparedRequests) Scan() error {
	if p.scanned {
		return nil
	}
	if p.evidence.manifest == nil {
		exists, err := p.evidence.Exists("request-bodies.jsonl")
		if err != nil {
			return err
		}
		if !exists {
			p.entries = map[string]preparedEntry{}
			p.scanned = true
			return nil
		}
	}
	path, err := LocalFile(p.evidence.root, "request-bodies.jsonl")
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return NewEvidenceError("invalid_prepared_request")
	}
	f, err := os.Open(path)
	if err != nil {
		return NewEvidenceError("invalid_prepared_request")
	}
	defer f.Close()

	entries := map[string]preparedEntry{}
	var order []string
	var tails []string
	h := sha256.New()
	var size, prevOrdinal int64
	reader := bufio.NewReader(f)
	for {
		line, rErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			_, _ = h.Write(line)
			length := int64(len(line))
			if line[len(line)-1] != '\n' {
				tails = append(tails, fmt.Sprintf("truncated_tail_at_byte:%d", size))
			} else {
				if !utf8.Valid(line) {
					return NewEvidenceError("invalid_prepared_request")
				}
				parsed, pErr := canonicaljson.ParseStrict(line)
				if pErr != nil {
					return NewEvidenceError("invalid_prepared_request")
				}
				recMap, ok := asMap(parsed)
				if !ok {
					return NewEvidenceError("invalid_prepared_request")
				}
				rec, vErr := validatePreparedRequestRecord(recMap)
				if vErr != nil {
					return vErr
				}
				if idErr := p.evidence.checkIdentity(recMap); idErr != nil {
					return idErr
				}
				if _, dup := entries[rec.RequestID]; dup || rec.Ordinal <= prevOrdinal {
					return NewEvidenceError("duplicate_or_misordered_prepared_request")
				}
				entries[rec.RequestID] = preparedEntry{
					offset:     size,
					length:     length,
					lineSHA256: SHA256Bytes(line),
					phase:      rec.Phase,
					bodySHA256: rec.BodySHA256,
					ordinal:    rec.Ordinal,
				}
				order = append(order, rec.RequestID)
				prevOrdinal = rec.Ordinal
			}
			size += length
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return NewEvidenceError("invalid_prepared_request")
		}
	}
	p.tails = tails
	p.evidence.containerTails["request-bodies.jsonl"] = append([]string(nil), tails...)
	p.evidence.reads.hashes["request-bodies.jsonl"] = hex.EncodeToString(h.Sum(nil))
	p.evidence.reads.sizes["request-bodies.jsonl"] = size
	if len(tails) > 0 && p.evidence.manifest != nil {
		return NewEvidenceError("sealed_jsonl_truncated")
	}
	if err := p.evidence.checkSealed("request-bodies.jsonl"); err != nil {
		return err
	}
	p.entries = entries
	p.order = order
	p.scanned = true
	return nil
}

// RecordByID re-reads and verifies the exact byte range of reqID from request-bodies.jsonl.
func (p *PreparedRequests) RecordByID(reqID string) (*PreparedRequestRecord, error) {
	if err := p.Scan(); err != nil {
		return nil, err
	}
	if cached, ok := p.rows[reqID]; ok {
		cp := cached
		return &cp, nil
	}
	entry, ok := p.entries[reqID]
	if !ok {
		return nil, NewEvidenceError("request_snapshot_missing")
	}
	path, err := LocalFile(p.evidence.root, "request-bodies.jsonl")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, NewEvidenceError("request_body_changed")
	}
	defer f.Close()
	totalSize, err := f.Seek(0, io.SeekEnd)
	if err != nil || totalSize != p.evidence.reads.sizes["request-bodies.jsonl"] {
		return nil, NewEvidenceError("request_body_changed")
	}
	if _, err := f.Seek(entry.offset, io.SeekStart); err != nil {
		return nil, NewEvidenceError("request_body_changed")
	}
	buf := make([]byte, entry.length)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, NewEvidenceError("request_body_changed")
	}
	if SHA256Bytes(buf) != entry.lineSHA256 {
		return nil, NewEvidenceError("request_body_changed")
	}
	parsed, err := canonicaljson.ParseStrict(buf)
	if err != nil {
		return nil, NewEvidenceError("request_body_changed")
	}
	recMap, ok := asMap(parsed)
	if !ok {
		return nil, NewEvidenceError("request_body_changed")
	}
	rec, err := validatePreparedRequestRecord(recMap)
	if err != nil {
		return nil, err
	}
	p.rows[reqID] = rec
	return &rec, nil
}

// Row validates event identity and phase against the verified prepared request record.
func (p *PreparedRequests) Row(event map[string]any) (*PreparedRequestRecord, error) {
	if err := p.Scan(); err != nil {
		return nil, err
	}
	if err := p.evidence.checkIdentity(event); err != nil {
		return nil, err
	}
	reqID, _ := event["request_id"].(string)
	phase, _ := event["phase"].(string)
	rec, err := p.RecordByID(reqID)
	if err != nil {
		return nil, err
	}
	if phase != rec.Phase {
		return nil, NewEvidenceError("request_body_identity_mismatch")
	}
	return rec, nil
}
