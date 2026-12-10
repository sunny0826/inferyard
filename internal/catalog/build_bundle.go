package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"inferyard/internal/contracts/canonicaljson"
)

const BundleMetaDefinition = "catalog-bundle-meta.v1"

// BuildBundleOptions configures BuildCatalogBundle matching tools/build_catalog_bundle.py.
type BuildBundleOptions struct {
	OutPath      string
	SHA256Out    string
	MetaOut      string
	SourceCommit string
	Now          func() time.Time
}

// BuildBundleMeta mirrors catalog-bundle-meta.v1 produced by tools/build_catalog_bundle.py.
type BuildBundleMeta struct {
	SchemaVersion         int    `json:"schema_version"`
	Definition            string `json:"definition"`
	SHA256                string `json:"sha256"`
	Bytes                 int    `json:"bytes"`
	FamilyCount           int    `json:"family_count"`
	EvidenceArtifactCount int    `json:"evidence_artifact_count"`
	GeneratedAt           string `json:"generated_at"`
	SourceCommit          string `json:"source_commit,omitempty"`
}

// BuildBundleResult returns the built bundle bytes, metadata, and written output paths.
type BuildBundleResult struct {
	OutPath   string          `json:"out,omitempty"`
	Raw       []byte          `json:"-"`
	Meta      BuildBundleMeta `json:"meta"`
	SHA256Out string          `json:"sha256_out,omitempty"`
	MetaOut   string          `json:"meta_out,omitempty"`
}

// BuildCatalogBundle validates modelsDir via VerifyModelsDir, builds a deterministic
// 2-space-indented UTF-8 catalog.bundle.json matching tools/build_catalog_bundle.py,
// computes its SHA-256, and writes optional bundle, .sha256, and catalog-meta.json outputs.
func BuildCatalogBundle(modelsDir string, opts BuildBundleOptions) (BuildBundleResult, error) {
	dir := strings.TrimSpace(modelsDir)
	if dir == "" {
		dir = FindRepoModelsDir()
	}
	report, err := VerifyModelsDir(dir)
	if err != nil {
		return BuildBundleResult{}, err
	}
	if len(report.Errors) > 0 {
		limit := min(len(report.Errors), 20)
		return BuildBundleResult{}, fmt.Errorf("catalog validation failed:\n%s", strings.Join(report.Errors[:limit], "\n"))
	}

	catBytes, err := os.ReadFile(filepath.Join(dir, "catalog.json"))
	if err != nil {
		return BuildBundleResult{}, err
	}
	catNode, err := parseOrderedJSON(catBytes)
	if err != nil {
		return BuildBundleResult{}, fmt.Errorf("parse catalog.json: %w", err)
	}
	evObj, err := readOrderedEvidenceMap(filepath.Join(dir, "evidence"))
	if err != nil {
		return BuildBundleResult{}, err
	}
	envelope := &orderedObject{
		fields: []orderedField{
			{key: "catalog", value: catNode},
			{key: "evidence", value: evObj},
		},
	}
	raw, err := marshalOrderedIndent(envelope)
	if err != nil {
		return BuildBundleResult{}, fmt.Errorf("encode catalog bundle: %w", err)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	meta := BuildBundleMeta{
		SchemaVersion:         1,
		Definition:            BundleMetaDefinition,
		SHA256:                sha256Hex(raw),
		Bytes:                 len(raw),
		FamilyCount:           report.FamilyCount,
		EvidenceArtifactCount: len(evObj.fields),
		GeneratedAt:           nowFn().UTC().Format("2006-01-02T15:04:05.000000+00:00"),
		SourceCommit:          strings.TrimSpace(opts.SourceCommit),
	}
	if err := writeBundleOutputs(raw, meta, opts); err != nil {
		return BuildBundleResult{}, err
	}
	return BuildBundleResult{
		OutPath:   opts.OutPath,
		Raw:       raw,
		Meta:      meta,
		SHA256Out: opts.SHA256Out,
		MetaOut:   opts.MetaOut,
	}, nil
}

func writeBundleOutputs(raw []byte, meta BuildBundleMeta, opts BuildBundleOptions) error {
	if opts.OutPath != "" {
		if err := writeFileAtomic(opts.OutPath, raw); err != nil {
			return fmt.Errorf("write bundle %s: %w", opts.OutPath, err)
		}
	}
	if opts.SHA256Out != "" {
		outName := cacheBundleName
		if opts.OutPath != "" {
			outName = filepath.Base(opts.OutPath)
		}
		line := fmt.Sprintf("%s  %s\n", meta.SHA256, outName)
		if err := writeFileAtomic(opts.SHA256Out, []byte(line)); err != nil {
			return fmt.Errorf("write sha256 %s: %w", opts.SHA256Out, err)
		}
	}
	if opts.MetaOut != "" {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(meta); err != nil {
			return fmt.Errorf("encode meta: %w", err)
		}
		if err := writeFileAtomic(opts.MetaOut, buf.Bytes()); err != nil {
			return fmt.Errorf("write meta %s: %w", opts.MetaOut, err)
		}
	}
	return nil
}

type orderedField struct {
	key   string
	value any
}

type orderedObject struct {
	fields []orderedField
}

func (o *orderedObject) get(key string) (any, bool) {
	for _, f := range o.fields {
		if f.key == key {
			return f.value, true
		}
	}
	return nil, false
}

func (o *orderedObject) set(key string, val any) {
	for i := range o.fields {
		if o.fields[i].key == key {
			o.fields[i].value = val
			return
		}
	}
	o.fields = append(o.fields, orderedField{key: key, value: val})
}

func readOrderedEvidenceMap(evidenceDir string) (*orderedObject, error) {
	evObj := &orderedObject{}
	entries, err := os.ReadDir(evidenceDir)
	if err != nil {
		if os.IsNotExist(err) {
			return evObj, nil
		}
		return nil, fmt.Errorf("read evidence dir %s: %w", evidenceDir, err)
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(evidenceDir, ent.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("read evidence file %s: %w", ent.Name(), readErr)
		}
		node, parseErr := parseOrderedJSON(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("parse evidence file %s: %w", ent.Name(), parseErr)
		}
		doc, ok := node.(*orderedObject)
		if !ok {
			continue
		}
		artIDVal, _ := doc.get("artifact_id")
		entriesVal, _ := doc.get("entries")
		artID, okID := artIDVal.(string)
		rawList, okList := entriesVal.([]any)
		if !okID || artID == "" || !okList {
			continue
		}
		filtered := make([]any, 0, len(rawList))
		for _, item := range rawList {
			if obj, ok := item.(*orderedObject); ok {
				filtered = append(filtered, obj)
			}
		}
		evObj.set(artID, filtered)
	}
	return evObj, nil
}

func parseOrderedJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := parseOrderedValue(dec, 0)
	if err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON data")
	}
	return val, nil
}

func parseOrderedValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, errors.New("json nesting limit exceeded")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		obj := &orderedObject{}
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := kTok.(string)
			if !ok {
				return nil, fmt.Errorf("expected string key, got %T", kTok)
			}
			val, err := parseOrderedValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			obj.set(key, val)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return obj, nil
	case '[':
		items := []any{}
		for dec.More() {
			val, err := parseOrderedValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, val)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return items, nil
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func marshalOrderedIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeOrderedValue(&buf, v, 0); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func writeOrderedValue(buf *bytes.Buffer, v any, depth int) error {
	switch x := v.(type) {
	case *orderedObject:
		if len(x.fields) == 0 {
			buf.WriteString("{}")
			return nil
		}
		buf.WriteString("{\n")
		for i, f := range x.fields {
			writeIndent(buf, depth+1)
			keyBytes, err := canonicaljson.Marshal(f.key, canonicaljson.Options{})
			if err != nil {
				return err
			}
			buf.Write(keyBytes)
			buf.WriteString(": ")
			if err := writeOrderedValue(buf, f.value, depth+1); err != nil {
				return err
			}
			if i+1 < len(x.fields) {
				buf.WriteByte(',')
			}
			buf.WriteByte('\n')
		}
		writeIndent(buf, depth)
		buf.WriteByte('}')
		return nil
	case []any:
		if len(x) == 0 {
			buf.WriteString("[]")
			return nil
		}
		buf.WriteString("[\n")
		for i, item := range x {
			writeIndent(buf, depth+1)
			if err := writeOrderedValue(buf, item, depth+1); err != nil {
				return err
			}
			if i+1 < len(x) {
				buf.WriteByte(',')
			}
			buf.WriteByte('\n')
		}
		writeIndent(buf, depth)
		buf.WriteByte(']')
		return nil
	default:
		leaf, err := canonicaljson.Marshal(x, canonicaljson.Options{})
		if err != nil {
			return err
		}
		buf.Write(leaf)
		return nil
	}
}

func writeIndent(buf *bytes.Buffer, depth int) {
	for range depth {
		buf.WriteString("  ")
	}
}
