package main

import (
	"encoding/json"
	"fmt"
	"net/http"
)

const minCompressSize = 1024

// sendTaskResult posts a task result to GLPI, gzipped unless disabled or small.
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
	// Small bodies (most query results) would grow with gzip's overhead.
	if !opts.noCompress && len(body) >= minCompressSize {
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
