package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"glpi-agent-go/internal/store"
)

// task is one entry of the GET /Inventory/V2/Tasks response.
type task struct {
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"`
}

type runOptions struct {
	glpiInventory    string
	inventoryTimeout time.Duration
	resultTimeout    time.Duration
	noCompress       bool
	printInventory   bool
	queryLimits      store.Limits
}

// runner runs the tasks of one run. The inventory is collected at most once
// and shared: the inventory task sends it, query tasks run on it.
type runner struct {
	st   *State
	opts runOptions

	inventoryDone bool
	inventory     []byte // compact JSON
	inventoryErr  error

	db    *store.Store
	dbErr error
}

func runRun(args []string) error {
	var opts runOptions
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	stateDir := fs.String("state-dir", defaultStateDir(), "directory holding the agent state file")
	fs.StringVar(&opts.glpiInventory, "glpi-inventory", "glpi-inventory", "path of the Perl agent's glpi-inventory command")
	fs.DurationVar(&opts.inventoryTimeout, "inventory-timeout", 10*time.Minute, "maximum duration of an inventory")
	fs.DurationVar(&opts.resultTimeout, "result-timeout", 5*time.Minute, "maximum duration of a task result upload, server processing included")
	fs.BoolVar(&opts.noCompress, "no-compress", false, "send task results uncompressed (for debugging)")
	fs.BoolVar(&opts.printInventory, "print-inventory", false, "print the inventory JSON before sending it")
	fs.DurationVar(&opts.queryLimits.Timeout, "query-timeout", 5*time.Second, "time limit per query task")
	fs.IntVar(&opts.queryLimits.MaxRows, "query-max-rows", 1000, "row limit per query task")
	if err := fs.Parse(args); err != nil {
		return err
	}

	st, err := loadState(*stateDir)
	if err != nil {
		return err
	}
	if st.InventoryToken == "" {
		return fmt.Errorf("not enrolled (no inventory token in %s); run 'glpi-agent-go enroll' first", statePath(*stateDir))
	}
	if st.Server == "" {
		return fmt.Errorf("no server stored in %s (enrolled with an older version); re-enroll with 'glpi-agent-go enroll --force'", statePath(*stateDir))
	}

	endpoint := st.Server + tasksPath
	resp, err := doJSON(http.MethodGet, endpoint, st.InventoryToken, nil)
	if err != nil {
		return err
	}

	fmt.Printf("GET %s (deviceid=%s)\n", endpoint, st.DeviceID)
	fmt.Println("Status:", resp.Status)
	if !resp.OK() {
		fmt.Println(prettyBody(resp.Body))
		return fmt.Errorf("server returned %s", resp.Status)
	}

	var tasksResp struct {
		Tasks []task `json:"tasks"`
	}
	if err := json.Unmarshal(resp.Body, &tasksResp); err != nil {
		return fmt.Errorf("parsing tasks response: %w", err)
	}
	fmt.Printf("%d task(s) to run\n", len(tasksResp.Tasks))

	r := &runner{st: st, opts: opts}
	defer r.close()

	// Run every task even if one fails, then report the failures.
	var errs []error
	for i, t := range tasksResp.Tasks {
		fmt.Printf("\n== Task %d/%d: %s\n", i+1, len(tasksResp.Tasks), t.Type)
		var err error
		switch t.Type {
		case "inventory":
			err = r.inventoryTask()
		case "query":
			err = r.queryTask(t.Config)
		default:
			fmt.Printf("Skipped: unsupported task type %q\n", t.Type)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			errs = append(errs, fmt.Errorf("task %d (%s): %w", i+1, t.Type, err))
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func (r *runner) close() {
	if r.db != nil {
		r.db.Close()
	}
}

// getInventory collects the inventory on first call, then returns the same
// result (or error) on every later call.
func (r *runner) getInventory() ([]byte, error) {
	if !r.inventoryDone {
		r.inventoryDone = true
		ctx, cancel := context.WithTimeout(context.Background(), r.opts.inventoryTimeout)
		r.inventory, r.inventoryErr = collectInventory(ctx, r.opts.glpiInventory, r.st.DeviceID)
		cancel()
	}
	return r.inventory, r.inventoryErr
}

// getStore loads the inventory into an in-memory SQLite database on first
// call, then returns the same database (or error) on every later call.
func (r *runner) getStore() (*store.Store, error) {
	if r.db != nil || r.dbErr != nil {
		return r.db, r.dbErr
	}

	inv, err := r.getInventory()
	if err != nil {
		r.dbErr = fmt.Errorf("no inventory to query: %w", err)
		return nil, r.dbErr
	}

	// Numbers as json.Number: big integers stay exact in SQLite.
	dec := json.NewDecoder(bytes.NewReader(inv))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		r.dbErr = fmt.Errorf("decoding inventory: %w", err)
		return nil, r.dbErr
	}

	db, rep, err := store.New(context.Background(), m, store.Options{})
	if err != nil {
		r.dbErr = fmt.Errorf("loading inventory into SQLite: %w", err)
		return nil, r.dbErr
	}
	r.db = db

	tables, rows := 0, 0
	for _, n := range rep.Rows {
		if n > 0 {
			tables++
		}
		rows += n
	}
	fmt.Printf("Inventory loaded into SQLite: %d rows in %d non-empty tables\n", rows, tables)
	if len(rep.UnknownSections) > 0 {
		fmt.Fprintf(os.Stderr, "warning: sections not in the inventory schema, not loaded: %s\n", strings.Join(rep.UnknownSections, ", "))
	}
	var withUnknown []string
	for table := range rep.UnknownFields {
		withUnknown = append(withUnknown, table)
	}
	sort.Strings(withUnknown)
	for _, table := range withUnknown {
		fmt.Fprintf(os.Stderr, "warning: %s: fields not in the inventory schema, not loaded: %s\n", table, strings.Join(rep.UnknownFields[table], ", "))
	}
	return r.db, nil
}

func (r *runner) inventoryTask() error {
	inv, err := r.getInventory()
	if err != nil {
		return err
	}
	if r.opts.printInventory {
		fmt.Println(prettyBody(inv))
	}
	return sendTaskResult(r.st, "inventory", inv, r.opts)
}
