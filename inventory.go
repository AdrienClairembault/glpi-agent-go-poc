package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// collectInventory runs the Perl agent's `glpi-inventory --json` and returns
// the inventory with its deviceid replaced by ours: glpi-inventory uses the
// Perl agent's own device ID, but GLPI only accepts the enrolled one.
//
// The result is compact JSON. glpi-inventory's messages (stderr) are relayed to our stderr.
func collectInventory(ctx context.Context, glpiInventory, deviceID string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, glpiInventory, "--json")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s timed out", glpiInventory)
		}
		return nil, fmt.Errorf("running %s --json: %w", glpiInventory, err)
	}

	// Raw values: only the top-level deviceid is changed, the rest is kept
	// byte for byte (no float rounding of large numbers).
	var inv map[string]json.RawMessage
	if err := json.Unmarshal(stdout.Bytes(), &inv); err != nil {
		return nil, fmt.Errorf("%s returned invalid JSON: %w (output starts with %q)", glpiInventory, err, head(stdout.String(), 80))
	}
	if _, ok := inv["content"]; !ok {
		return nil, fmt.Errorf("%s returned an inventory without content", glpiInventory)
	}

	id, err := json.Marshal(deviceID)
	if err != nil {
		return nil, err
	}
	inv["deviceid"] = id

	return json.Marshal(inv)
}

func head(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
