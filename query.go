package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"

	"glpi-agent-go/internal/store"
)

// Limits of a query result accepted by GLPI (see PolicyResult).
const (
	maxRowsJSONSize = 1 << 20 // encoded "rows"
	maxErrorLength  = 65535   // "error", in bytes
)

// queryConfig is the config of a "query" task: a GLPI policy.
type queryConfig struct {
	ID    *int   `json:"id"`
	Name  string `json:"name"`
	Query string `json:"query"`
}

// queryTask runs a policy's SQL query on the inventory and sends the result:
// {"id": <policy>, "rows": [...]} or, if the query could not run,
// {"id": <policy>, "error": "..."}. A query error is a valid result for
// GLPI: the task only fails if the result cannot be delivered.
func (r *runner) queryTask(rawConfig json.RawMessage) error {
	var cfg queryConfig
	if err := json.Unmarshal(rawConfig, &cfg); err != nil {
		return fmt.Errorf("invalid query task config: %w", err)
	}
	if cfg.ID == nil {
		return errors.New("invalid query task config: no policy id")
	}
	id := *cfg.ID

	rows, err := r.runQuery(cfg.Query)
	var result []byte
	if err != nil {
		fmt.Printf("Policy #%d %q: failed: %v\n", id, cfg.Name, err)
		result, err = json.Marshal(struct {
			ID    int    `json:"id"`
			Error string `json:"error"`
		}{id, truncateUTF8(err.Error(), maxErrorLength)})
	} else {
		fmt.Printf("Policy #%d %q: %d row(s)\n", id, cfg.Name, rows.count)
		result, err = json.Marshal(struct {
			ID   int             `json:"id"`
			Rows json.RawMessage `json:"rows"`
		}{id, rows.json})
	}
	if err != nil {
		return err
	}
	return sendTaskResult(r.st, "query", result, r.opts)
}

type encodedRows struct {
	json  json.RawMessage
	count int
}

// runQuery runs the query and encodes its rows for GLPI. Any error, including
// a result GLPI would refuse (too many rows, too large), is meant to be sent
// as the policy's error.
func (r *runner) runQuery(query string) (*encodedRows, error) {
	db, err := r.getStore()
	if err != nil {
		return nil, err
	}

	res, err := db.Query(context.Background(), query, r.opts.queryLimits)
	if err != nil {
		return nil, err
	}
	// Partial rows would be taken for the full result: refuse them.
	if res.Truncated {
		return nil, fmt.Errorf("the query returned more than %d rows (agent limit)", r.opts.queryLimits.MaxRows)
	}

	b, err := encodeRows(res)
	if err != nil {
		return nil, err
	}
	if len(b) > maxRowsJSONSize {
		return nil, fmt.Errorf("the query result is too large: %s, the server accepts %s", humanSize(len(b)), humanSize(maxRowsJSONSize))
	}
	return &encodedRows{json: b, count: len(res.Rows)}, nil
}

// encodeRows encodes the rows as a list of objects, keys in the column order
// of the query (Go maps would sort them). Duplicate column names get a
// suffix (name, name_2...) instead of overwriting each other.
func encodeRows(res *store.Result) ([]byte, error) {
	// Reserve every original name first, so that a renamed duplicate cannot
	// take the name of a later column (name, name, name_2 -> name_3).
	taken := map[string]bool{}
	for _, col := range res.Columns {
		taken[col] = true
	}
	keys := make([][]byte, len(res.Columns))
	used := map[string]bool{}
	for i, col := range res.Columns {
		name := col
		if used[name] {
			for n := 2; taken[name]; n++ {
				name = col + "_" + strconv.Itoa(n)
			}
			taken[name] = true
		}
		used[name] = true
		k, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		keys[i] = k
	}

	var buf bytes.Buffer
	buf.WriteByte('[')
	for r, row := range res.Rows {
		if r > 0 {
			buf.WriteByte(',')
		}
		buf.WriteByte('{')
		for i, v := range row {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.Write(keys[i])
			buf.WriteByte(':')
			// JSON has no NaN or infinity (e.g. SELECT 1e999): send them as text.
			if f, ok := v.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
				v = strconv.FormatFloat(f, 'g', -1, 64)
			}
			b, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("encoding column %s: %w", res.Columns[i], err)
			}
			buf.Write(b)
		}
		buf.WriteByte('}')
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

// truncateUTF8 cuts s to at most n bytes without splitting a character.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
