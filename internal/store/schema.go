package store

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The official inventory format schema (glpi-project/inventory_format,
// MIT license), copied from GLPI's vendor directory. See SCHEMA.md.
//
//go:embed inventory.schema.json
var schemaJSON []byte

type columnDef struct {
	Name string
	Type string // TEXT, INTEGER or REAL
}

type tableDef struct {
	Name    string
	Columns []columnDef
	Single  bool // the section is an object (bios, hardware...): one row
}

// schemaTables turns each section of the inventory "content" into a table.
// Every table and column in the schema exists in the database, even when this
// machine's inventory lacks it, so a query written for any machine compiles.
func schemaTables() ([]tableDef, error) {
	var root map[string]any
	if err := json.Unmarshal(schemaJSON, &root); err != nil {
		return nil, fmt.Errorf("inventory schema: %w", err)
	}
	sections, ok := dig(root, "properties", "content", "properties").(map[string]any)
	if !ok {
		return nil, fmt.Errorf("inventory schema: no content properties")
	}

	var tables []tableDef
	for _, name := range sortedKeys(sections) {
		node := resolve(root, sections[name])
		var props map[string]any
		single := false
		switch typeOf(node) {
		case "array":
			props, _ = resolve(root, node["items"])["properties"].(map[string]any)
		case "object":
			props, _ = node["properties"].(map[string]any)
			single = true
		}
		if len(props) == 0 {
			continue // scalar sections (versionclient) go in the "inventory" table
		}
		t := tableDef{Name: name, Single: single}
		for _, col := range sortedKeys(props) {
			t.Columns = append(t.Columns, columnDef{Name: col, Type: sqlType(typeOf(resolve(root, props[col])))})
		}
		tables = append(tables, t)
	}
	return tables, nil
}

// sqlType maps JSON schema types to SQLite. Objects and arrays are stored as
// JSON text, usable with SQLite's json_each() / ->> operators.
func sqlType(jsonType string) string {
	switch jsonType {
	case "integer", "boolean":
		return "INTEGER"
	case "number":
		return "REAL"
	default:
		return "TEXT"
	}
}

// typeOf returns a node's JSON type; for ["string", "null"] the first non-null one.
func typeOf(node map[string]any) string {
	switch t := node["type"].(type) {
	case string:
		return t
	case []any:
		for _, v := range t {
			if s, ok := v.(string); ok && s != "null" {
				return s
			}
		}
	}
	return ""
}

// resolve follows local "$ref": "#/definitions/date" pointers.
func resolve(root map[string]any, v any) map[string]any {
	node, _ := v.(map[string]any)
	for range 10 {
		ref, ok := node["$ref"].(string)
		if !ok || !strings.HasPrefix(ref, "#/") {
			return node
		}
		var parts []string
		for _, p := range strings.Split(ref[2:], "/") {
			parts = append(parts, strings.NewReplacer("~1", "/", "~0", "~").Replace(p))
		}
		node, _ = dig(root, parts...).(map[string]any)
	}
	return node
}

func dig(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
