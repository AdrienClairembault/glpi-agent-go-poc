package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	enrollPath     = "/Inventory/V2/Enroll"
	tasksPath      = "/Inventory/V2/Tasks"
	taskResultPath = "/Inventory/V2/TaskResult"

	userAgent = "glpi-agent-go/dev"
)

// defaultTimeout bounds each request. Result uploads use a longer one: GLPI
// can take minutes to process an inventory.
const defaultTimeout = 30 * time.Second

var httpClient = &http.Client{}

// normalizeServer validates a GLPI server base URL and returns it without a
// trailing slash. Any subpath (e.g. http://host/glpi) is kept.
func normalizeServer(server string) (string, error) {
	u, err := url.Parse(server)
	if err != nil {
		return "", fmt.Errorf("invalid server URL %q: %w", server, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("invalid server URL %q: scheme must be http or https", server)
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid server URL %q: missing host", server)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// response is a fully read HTTP response.
type response struct {
	StatusCode int
	Status     string
	Body       []byte
}

func (r *response) OK() bool { return r.StatusCode >= 200 && r.StatusCode <= 299 }

// doJSON sends a request authenticated with a bearer token. payload, when not
// nil, is sent as a JSON body.
func doJSON(method, endpoint, bearer string, payload any) (*response, error) {
	var body []byte
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = b
	}
	return doRequest(method, endpoint, bearer, body, "", defaultTimeout)
}

// doRequest sends a request authenticated with a bearer token. body, when not
// nil, is JSON, already encoded with contentEncoding if that is not empty.
func doRequest(method, endpoint, bearer string, body []byte, contentEncoding string, timeout time.Duration) (*response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if contentEncoding != "" {
		req.Header.Set("Content-Encoding", contentEncoding)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request to %s failed: %w", endpoint, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response from %s: %w", endpoint, err)
	}
	return &response{StatusCode: resp.StatusCode, Status: resp.Status, Body: respBody}, nil
}

// prettyBody returns the body indented if it is JSON, as is otherwise.
func prettyBody(body []byte) string {
	var out bytes.Buffer
	if err := json.Indent(&out, body, "", "  "); err != nil {
		return string(body)
	}
	return out.String()
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// humanSize formats a byte count, e.g. 1.5 MiB.
func humanSize(n int) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := unit, 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
