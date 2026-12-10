package schemas

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	rootassets "inferyard"
)

// ExportedSchemas lists the 10 external JSON Schema contracts in canonical sorted order.
var ExportedSchemas = []string{
	"bundle",
	"config_input",
	"context_speed_result",
	"engine_check",
	"manifest",
	"matrix_plan",
	"matrix_summary",
	"model_catalog",
	"serve_plan",
	"studio_report",
}

// RawBytes returns the embedded UTF-8 JSON Schema document bytes for name.
func RawBytes(name string) ([]byte, error) {
	if !slices.Contains(ExportedSchemas, name) {
		return nil, fmt.Errorf("unknown schema %q", name)
	}
	raw, err := rootassets.SchemasFS.ReadFile("cli/schemas/" + name + ".schema.json")
	if err != nil {
		return nil, fmt.Errorf("read embedded schema %s: %w", name, err)
	}
	return raw, nil
}

// Compile compiles the named Draft 2020-12 schema for runtime validation.
func Compile(name string) (*jsonschema.Schema, error) {
	raw, err := RawBytes(name)
	if err != nil {
		return nil, err
	}
	return CompileBytes("urn:inferyard:schema:"+name, raw)
}

// CompileBytes compiles raw JSON Schema bytes with Draft 2020-12 validation.
func CompileBytes(url string, raw []byte) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse schema %s: %w", url, err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("add schema resource %s: %w", url, err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		return nil, fmt.Errorf("compile schema %s: %w", url, err)
	}
	return sch, nil
}

// Export writes or checks the 10 exported *.schema.json files inside targetDir.
func Export(targetDir string, checkOnly bool) ([]string, error) {
	expected := make(map[string][]byte, len(ExportedSchemas))
	for _, name := range ExportedSchemas {
		raw, err := RawBytes(name)
		if err != nil {
			return nil, err
		}
		if err := validateSchemaFormat(name, raw); err != nil {
			return nil, err
		}
		expected[name+".schema.json"] = raw
	}
	obsolete, err := findObsoleteSchemas(targetDir, expected)
	if err != nil {
		return nil, err
	}
	var stale []string
	if checkOnly {
		stale = append(stale, obsolete...)
	} else {
		for _, rel := range obsolete {
			if err := os.Remove(filepath.Join(targetDir, rel)); err != nil {
				return nil, err
			}
		}
	}
	for _, name := range ExportedSchemas {
		rel := name + ".schema.json"
		dst := filepath.Join(targetDir, rel)
		want := expected[rel]
		if checkOnly {
			got, readErr := os.ReadFile(dst)
			if readErr != nil || !bytes.Equal(got, want) {
				stale = append(stale, rel)
			}
			continue
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dst, want, 0o644); err != nil {
			return nil, err
		}
	}
	sort.Strings(stale)
	return stale, nil
}

func validateSchemaFormat(name string, raw []byte) error {
	if _, err := CompileBytes("urn:inferyard:schema:"+name, raw); err != nil {
		return err
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		return fmt.Errorf("schema %s missing trailing newline", name)
	}
	var check any
	if err := json.Unmarshal(raw, &check); err != nil {
		return fmt.Errorf("schema %s invalid JSON: %w", name, err)
	}
	return nil
}

func findObsoleteSchemas(targetDir string, expected map[string][]byte) ([]string, error) {
	if _, err := os.Stat(targetDir); os.IsNotExist(err) {
		return nil, nil
	}
	var obsolete []string
	err := filepath.WalkDir(targetDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".schema.json") {
			return nil
		}
		rel, err := filepath.Rel(targetDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if _, ok := expected[relSlash]; !ok {
			obsolete = append(obsolete, relSlash)
		}
		return nil
	})
	sort.Strings(obsolete)
	return obsolete, err
}
