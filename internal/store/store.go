// Package store loads an inventory into an in-memory SQLite database and runs
// read-only queries on it.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Store is an inventory in SQLite. One table per inventory section
// (softwares, operatingsystem...), plus "inventory" with the message's metadata.
// Once New returns, the database only accepts reads.
type Store struct {
	mu     sync.Mutex
	db     *sql.DB
	conn   *sql.Conn // the only connection: each one would be a separate in-memory database
	tables []tableDef
}

type Options struct {
	// SaveTo writes a copy of the database to this file (replacing it),
	// to explore it with the sqlite3 shell. Empty: no copy.
	SaveTo string
}

// Report says what was loaded.
type Report struct {
	Rows            map[string]int      // rows per table
	UnknownSections []string            // inventory sections the schema doesn't know (not loaded)
	UnknownFields   map[string][]string // per table, fields the schema doesn't know (not loaded)
}

// Limits bound one query.
type Limits struct {
	Timeout time.Duration
	MaxRows int
}

// Result of a query. Values are nil, int64, float64 or string.
type Result struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	Truncated bool     `json:"truncated,omitempty"` // more rows than Limits.MaxRows
}

// TableInfo describes a table, for listing.
type TableInfo struct {
	Name    string
	Columns []string
}

// New builds the database from an inventory message, decoded with numbers as
// json.Number (json.Decoder.UseNumber) so that big integers stay exact.
func New(ctx context.Context, inv map[string]any, opt Options) (*Store, Report, error) {
	tables, err := schemaTables()
	if err != nil {
		return nil, Report{}, err
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, Report{}, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, Report{}, err
	}
	s := &Store{db: db, conn: conn, tables: tables}

	rep, err := s.load(ctx, inv)
	if err == nil && opt.SaveTo != "" {
		err = s.saveTo(ctx, opt.SaveTo)
	}
	if err == nil {
		err = s.lockDown(ctx)
	}
	if err != nil {
		s.Close()
		return nil, Report{}, err
	}
	return s, rep, nil
}

func (s *Store) Close() error {
	return errors.Join(s.conn.Close(), s.db.Close())
}

// Tables lists the tables and their columns.
func (s *Store) Tables() []TableInfo {
	infos := []TableInfo{{Name: "inventory", Columns: []string{"deviceid", "itemtype", "versionclient", "loaded_at"}}}
	for _, t := range s.tables {
		info := TableInfo{Name: t.Name}
		for _, c := range t.Columns {
			info.Columns = append(info.Columns, c.Name)
		}
		infos = append(infos, info)
	}
	return infos
}

func (s *Store) load(ctx context.Context, inv map[string]any) (Report, error) {
	rep := Report{Rows: map[string]int{}, UnknownFields: map[string][]string{}}
	content, _ := inv["content"].(map[string]any)

	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `CREATE TABLE inventory (deviceid TEXT, itemtype TEXT, versionclient TEXT, loaded_at TEXT)`); err != nil {
		return rep, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO inventory VALUES (?, ?, ?, ?)`,
		sqlValue(inv["deviceid"]), sqlValue(inv["itemtype"]), sqlValue(content["versionclient"]),
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		return rep, err
	}

	known := map[string]bool{"versionclient": true}
	for _, t := range s.tables {
		known[t.Name] = true
		n, unknown, err := loadTable(ctx, tx, t, content[t.Name])
		if err != nil {
			return rep, fmt.Errorf("table %s: %w", t.Name, err)
		}
		rep.Rows[t.Name] = n
		if len(unknown) > 0 {
			rep.UnknownFields[t.Name] = unknown
		}
	}
	for name := range content {
		if !known[name] {
			rep.UnknownSections = append(rep.UnknownSections, name)
		}
	}
	sort.Strings(rep.UnknownSections)
	return rep, tx.Commit()
}

func loadTable(ctx context.Context, tx *sql.Tx, t tableDef, data any) (int, []string, error) {
	cols := make([]string, len(t.Columns))
	marks := make([]string, len(t.Columns))
	defs := make([]string, len(t.Columns))
	isColumn := map[string]bool{}
	for i, c := range t.Columns {
		cols[i] = quote(c.Name)
		marks[i] = "?"
		defs[i] = quote(c.Name) + " " + c.Type
		isColumn[c.Name] = true
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %s (%s)", quote(t.Name), strings.Join(defs, ", "))); err != nil {
		return 0, nil, err
	}

	var items []map[string]any
	switch v := data.(type) {
	case []any:
		for _, it := range v {
			if m, ok := it.(map[string]any); ok {
				items = append(items, m)
			}
		}
	case map[string]any:
		items = []map[string]any{v}
	}
	if len(items) == 0 {
		return 0, nil, nil
	}

	stmt, err := tx.PrepareContext(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quote(t.Name), strings.Join(cols, ", "), strings.Join(marks, ", ")))
	if err != nil {
		return 0, nil, err
	}
	defer stmt.Close()

	unknown := map[string]bool{}
	args := make([]any, len(t.Columns))
	for _, item := range items {
		for i, c := range t.Columns {
			args[i] = sqlValue(item[c.Name])
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return 0, nil, err
		}
		for k := range item {
			if !isColumn[k] {
				unknown[k] = true
			}
		}
	}
	var unknownList []string
	for k := range unknown {
		unknownList = append(unknownList, k)
	}
	sort.Strings(unknownList)
	return len(items), unknownList, nil
}

// sqlValue converts a JSON value: booleans become 0/1, objects and arrays JSON text.
func sqlValue(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	case string, int64, float64:
		return x
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}

func quote(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func (s *Store) saveTo(ctx context.Context, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_, err := s.conn.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// lockDown makes the connection read-only for the rest of its life.
// Queries come from the server, so they must not be able to write, read
// files (ATTACH), load extensions or change settings.
func (s *Store) lockDown(ctx context.Context) error {
	if _, err := s.conn.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
		return err
	}
	if _, err := sqlite.Limit(s.conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return err
	}
	return s.conn.Raw(func(driverConn any) error {
		r, ok := driverConn.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("sqlite driver does not support an authorizer")
		}
		return r.RegisterAuthorizer(readOnly)
	})
}

// readOnly allows reading tables, calling functions and recursive CTEs. Everything
// else (writes, PRAGMA, ATTACH, transactions, schema changes) is refused.
func readOnly(action sqlite.AuthorizerActionCode, _, arg2, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthSelect, sqlite.AuthRead, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthFunction:
		if strings.EqualFold(arg2, "load_extension") {
			return sqlite.AuthorizerDeny
		}
		return sqlite.AuthorizerOK
	}
	return sqlite.AuthorizerDeny
}

// Query runs one read-only SQL query.
func (s *Store) Query(ctx context.Context, query string, lim Limits) (*Result, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("empty query")
	}
	if lim.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, lim.Timeout)
		defer cancel()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.conn.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	res := &Result{Columns: cols, Rows: [][]any{}}
	for rows.Next() {
		if lim.MaxRows > 0 && len(res.Rows) == lim.MaxRows {
			res.Truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return res, nil
}
