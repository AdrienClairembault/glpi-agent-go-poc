package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const stateFileName = "state.json"

// State is the agent-owned persistent state. It is separate from user
// configuration and must survive restarts: losing it creates a duplicate
// asset on the GLPI server.
type State struct {
	DeviceID string `json:"deviceid"`
	// InventoryToken is returned once by the enroll endpoint and
	// authenticates the agent for inventory submissions.
	InventoryToken string `json:"inventory_token,omitempty"`
	// Server is the base URL of the GLPI server that issued InventoryToken.
	Server string `json:"server,omitempty"`
}

func statePath(dir string) string {
	return filepath.Join(dir, stateFileName)
}

// defaultStateDir returns the system-wide state directory for the current OS.
func defaultStateDir() string {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "GLPI-Agent-Go")
	case "darwin":
		return "/Library/Application Support/GLPI-Agent-Go"
	default:
		return "/var/lib/glpi-agent-go"
	}
}

// loadState reads the state file in dir. A missing file gives an empty state.
// A file that exists but cannot be parsed is an error: silently starting
// over would give this machine a new identity.
func loadState(dir string) (*State, error) {
	path := statePath(dir)

	st := &State{}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// First run.
	case err != nil:
		return nil, fmt.Errorf("reading state file: %w", err)
	default:
		if err := json.Unmarshal(data, st); err != nil {
			return nil, fmt.Errorf("state file %s is corrupt (fix or remove it manually): %w", path, err)
		}
	}
	return st, nil
}

// loadOrInitState is loadState, except that if the state holds no device ID
// yet, one is generated and saved before returning.
func loadOrInitState(dir string) (*State, error) {
	st, err := loadState(dir)
	if err != nil {
		return nil, err
	}

	if st.DeviceID != "" {
		return st, nil
	}

	id, err := generateDeviceID()
	if err != nil {
		return nil, err
	}
	st.DeviceID = id
	if err := saveState(dir, st); err != nil {
		return nil, err
	}
	return st, nil
}

// saveState writes the state atomically: temp file in the same directory,
// fsync, then rename over the old file. Permissions are restrictive because
// the state is expected to hold credentials in later iterations.
func saveState(dir string, st *State) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating state directory: %w", err)
	}

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, stateFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp state file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		return fmt.Errorf("setting state file permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("writing state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("syncing state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing state file: %w", err)
	}
	if err := os.Rename(tmpName, statePath(dir)); err != nil {
		return fmt.Errorf("replacing state file: %w", err)
	}
	committed = true

	// Persist the rename itself (directory entry). Not supported on Windows.
	if runtime.GOOS != "windows" {
		if d, err := os.Open(dir); err == nil {
			d.Sync()
			d.Close()
		}
	}
	return nil
}

// generateDeviceID mimics the Perl GLPI agent format: <hostname>-<YYYY-MM-DD-HH-MM-SS>.
func generateDeviceID() (string, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("getting hostname: %w", err)
	}
	return hostname + "-" + time.Now().Format("2006-01-02-15-04-05"), nil
}
