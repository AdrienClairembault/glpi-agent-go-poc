package store

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `{
  "action": "inventory",
  "deviceid": "pc-1-2026-01-01-00-00-00",
  "itemtype": "Computer",
  "content": {
    "versionclient": "GLPI-Agent-Go_v0.1.0",
    "operatingsystem": {"name": "Ubuntu", "version": "26.04", "timezone": {"name": "CET", "offset": "+0100"}},
    "softwares": [
      {"name": "firefox", "version": "140.0", "filesize": 123456789012, "no_remove": true},
      {"name": "curl", "version": "8.9", "not_in_schema": "x"}
    ],
    "local_groups": [{"id": "27", "name": "sudo", "members": ["alice", "bob"]}],
    "mystery_section": [{"a": 1}]
  }
}`

func newStore(t *testing.T, opt Options) (*Store, Report) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader([]byte(sample)))
	dec.UseNumber()
	var inv map[string]any
	if err := dec.Decode(&inv); err != nil {
		t.Fatal(err)
	}
	st, rep, err := New(context.Background(), inv, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, rep
}

func query(t *testing.T, st *Store, sql string) *Result {
	t.Helper()
	res, err := st.Query(context.Background(), sql, Limits{Timeout: time.Second, MaxRows: 100})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func TestLoad(t *testing.T) {
	st, rep := newStore(t, Options{})

	if rep.Rows["softwares"] != 2 || rep.Rows["operatingsystem"] != 1 || rep.Rows["local_groups"] != 1 {
		t.Errorf("rows = %v", rep.Rows)
	}
	if strings.Join(rep.UnknownSections, ",") != "mystery_section" {
		t.Errorf("unknown sections = %v", rep.UnknownSections)
	}
	if strings.Join(rep.UnknownFields["softwares"], ",") != "not_in_schema" {
		t.Errorf("unknown fields = %v", rep.UnknownFields)
	}

	// Typed values: big integers stay exact, booleans become 0/1.
	res := query(t, st, `SELECT filesize, no_remove FROM softwares WHERE name = 'firefox'`)
	if res.Rows[0][0] != int64(123456789012) || res.Rows[0][1] != int64(1) {
		t.Errorf("firefox = %v", res.Rows[0])
	}

	// Nested objects and arrays are JSON text.
	res = query(t, st, `SELECT timezone ->> '$.name' FROM operatingsystem`)
	if res.Rows[0][0] != "CET" {
		t.Errorf("timezone name = %v", res.Rows[0][0])
	}
	res = query(t, st, `SELECT m.value FROM local_groups g, json_each(g.members) m ORDER BY 1`)
	if len(res.Rows) != 2 || res.Rows[1][0] != "bob" {
		t.Errorf("members = %v", res.Rows)
	}

	// Metadata table.
	res = query(t, st, `SELECT deviceid, versionclient FROM inventory`)
	if res.Rows[0][0] != "pc-1-2026-01-01-00-00-00" || res.Rows[0][1] != "GLPI-Agent-Go_v0.1.0" {
		t.Errorf("inventory = %v", res.Rows)
	}
}

// A query written for any machine must compile here, even for sections this
// inventory doesn't have.
func TestSchemaTablesAlwaysExist(t *testing.T) {
	st, _ := newStore(t, Options{})
	res := query(t, st, `SELECT count(*), max(name) FROM antivirus`)
	if res.Rows[0][0] != int64(0) || res.Rows[0][1] != nil {
		t.Errorf("antivirus = %v", res.Rows)
	}
	query(t, st, `SELECT publisher, "from" FROM softwares`) // columns no item has
}

func TestReadOnly(t *testing.T) {
	st, _ := newStore(t, Options{})
	attachTarget := filepath.Join(t.TempDir(), "evil.db")

	refused := []string{
		`DELETE FROM softwares`,
		`UPDATE softwares SET name = 'x'`,
		`INSERT INTO softwares (name) VALUES ('x')`,
		`CREATE TABLE t (x)`,
		`DROP TABLE softwares`,
		`CREATE TEMP TABLE t (x)`,
		`ATTACH DATABASE '` + attachTarget + `' AS evil`,
		`PRAGMA query_only = OFF`,
		`SELECT load_extension('/tmp/x.so')`,
		`BEGIN`,
		`SELECT 1; DELETE FROM softwares`,
	}
	for _, sql := range refused {
		if _, err := st.Query(context.Background(), sql, Limits{Timeout: time.Second}); err == nil {
			t.Errorf("%s: accepted", sql)
		}
	}
	if _, err := os.Stat(attachTarget); err == nil {
		t.Error("ATTACH created a file")
	}
	if res := query(t, st, `SELECT count(*) FROM softwares`); res.Rows[0][0] != int64(2) {
		t.Errorf("softwares changed: %v", res.Rows)
	}
}

func TestLimits(t *testing.T) {
	st, _ := newStore(t, Options{})

	res, err := st.Query(context.Background(),
		`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c LIMIT 50) SELECT x FROM c`,
		Limits{Timeout: time.Second, MaxRows: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 10 || !res.Truncated {
		t.Errorf("rows = %d truncated = %v", len(res.Rows), res.Truncated)
	}

	start := time.Now()
	_, err = st.Query(context.Background(),
		`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c`,
		Limits{Timeout: 200 * time.Millisecond})
	if err == nil {
		t.Fatal("endless query finished")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("timeout took %v", d)
	}
	// The connection still works after an interrupted query.
	query(t, st, `SELECT 1`)
}

func TestSaveTo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inv.db")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	newStore(t, Options{SaveTo: path}) // replaces the existing file
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "SQLite format 3") {
		t.Error("not a SQLite file")
	}
}
