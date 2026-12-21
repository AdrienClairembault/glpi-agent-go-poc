package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
)

func runEnroll(args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ContinueOnError)
	token := fs.String("enrollment-token", "", "enrollment token (required)")
	server := fs.String("server", "", "GLPI server base URL, e.g. https://glpi.example.com (required)")
	stateDir := fs.String("state-dir", defaultStateDir(), "directory holding the agent state file")
	force := fs.Bool("force", false, "re-enroll even if an inventory token is already stored (replaces it, and uses one enrollment token use)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var missing []string
	if *token == "" {
		missing = append(missing, "--enrollment-token")
	}
	if *server == "" {
		missing = append(missing, "--server")
	}
	if len(missing) > 0 {
		fs.Usage()
		return fmt.Errorf("missing required flag(s): %s", strings.Join(missing, ", "))
	}

	baseURL, err := normalizeServer(*server)
	if err != nil {
		return err
	}
	endpoint := baseURL + enrollPath

	st, err := loadOrInitState(*stateDir)
	if err != nil {
		return err
	}
	if st.InventoryToken != "" && !*force {
		return fmt.Errorf("already enrolled (inventory token stored in %s); use --force to re-enroll", statePath(*stateDir))
	}

	resp, err := doJSON(http.MethodPost, endpoint, *token, map[string]string{"deviceid": st.DeviceID})
	if err != nil {
		return err
	}

	fmt.Printf("POST %s (deviceid=%s)\n", endpoint, st.DeviceID)
	fmt.Println("Status:", resp.Status)

	if !resp.OK() {
		fmt.Println(prettyBody(resp.Body))
		return fmt.Errorf("server returned %s", resp.Status)
	}

	// The response holds a secret: never print it.
	var enrollResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(resp.Body, &enrollResp); err != nil {
		return fmt.Errorf("parsing enroll response: %w", err)
	}
	if enrollResp.Token == "" {
		return errors.New("enroll response has no token")
	}

	// The token is only valid on the server that issued it: store both together.
	st.Server = baseURL
	st.InventoryToken = enrollResp.Token
	if err := saveState(*stateDir, st); err != nil {
		// The server returns the token only once: it is lost.
		return fmt.Errorf("enrolled, but saving the inventory token failed (re-enroll with --force once fixed): %w", err)
	}
	fmt.Println("Enrolled: inventory token saved to", statePath(*stateDir))
	return nil
}
