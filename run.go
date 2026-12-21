package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"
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

	// Run every task even if one fails, then report the failures.
	var errs []error
	for i, t := range tasksResp.Tasks {
		fmt.Printf("\n== Task %d/%d: %s\n", i+1, len(tasksResp.Tasks), t.Type)
		switch t.Type {
		case "inventory":
			if err := runInventoryTask(st, opts); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				errs = append(errs, fmt.Errorf("task %q: %w", t.Type, err))
			}
		default:
			fmt.Printf("Skipped: unsupported task type %q\n", t.Type)
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func runInventoryTask(st *State, opts runOptions) error {
	ctx, cancel := context.WithTimeout(context.Background(), opts.inventoryTimeout)
	inv, err := collectInventory(ctx, opts.glpiInventory, st.DeviceID)
	cancel()
	if err != nil {
		return err
	}
	if opts.printInventory {
		fmt.Println(prettyBody(inv))
	}
	return sendTaskResult(st, "inventory", inv, opts)
}

// sendTaskResult posts a task result to GLPI, gzipped unless disabled.
func sendTaskResult(st *State, taskType string, result json.RawMessage, opts runOptions) error {
	body, err := json.Marshal(struct {
		Task   string          `json:"task"`
		Result json.RawMessage `json:"result"`
	}{taskType, result})
	if err != nil {
		return err
	}

	size := humanSize(len(body))
	encoding := ""
	if !opts.noCompress {
		if body, err = gzipBytes(body); err != nil {
			return fmt.Errorf("compressing task result: %w", err)
		}
		encoding = "gzip"
		size += fmt.Sprintf(", %s gzipped", humanSize(len(body)))
	}

	endpoint := st.Server + taskResultPath
	fmt.Printf("POST %s (%s)\n", endpoint, size)
	resp, err := doRequest(http.MethodPost, endpoint, st.InventoryToken, body, encoding, opts.resultTimeout)
	if err != nil {
		return err
	}

	fmt.Println("Status:", resp.Status)
	fmt.Println(prettyBody(resp.Body))
	if !resp.OK() {
		return fmt.Errorf("server returned %s", resp.Status)
	}
	return nil
}
