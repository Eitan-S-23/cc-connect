package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestModelCatalogFixtureCLI(t *testing.T) {
	name := os.Getenv("CC_TEST_CATALOG_AGENT")
	if name == "" {
		return
	}
	state, err := os.ReadFile(os.Getenv("CC_TEST_CATALOG_STATE"))
	if err != nil || string(state) == "fail" {
		os.Exit(1)
	}
	id := string(state)
	i := slices.Index(os.Args, "--")
	if i < 0 {
		os.Exit(2)
	}
	args := strings.Join(os.Args[i+1:], " ")
	switch {
	case name == "antigravity" && args == "models":
		fmt.Printf("%s   Fixture\n", id)
	case name == "cursor" && args == "models":
		fmt.Printf("Available models\n%s - Fixture\n", id)
	case name == "opencode" && args == "models --refresh":
		fmt.Printf("fixture/%s\n", id)
	case name == "pi" && args == "--list-models":
		fmt.Printf("provider model context max-out thinking images\nfixture %s 128k 8k yes no\n", id)
	case name == "qoder" && args == "--list-models":
		fmt.Printf("Available models:\n%s - Fixture\n", id)
	case name == "gemini" && args == "--list-models --output-format json":
		_, _ = os.Stdout.Write(catalogFixtureJSON(id))
	case name == "copilot" && args == "--headless --stdio --no-auto-update":
		if err := serveCatalogRPCFixture(id); err != nil {
			os.Exit(2)
		}
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func serveCatalogRPCFixture(modelID string) error {
	in := bufio.NewReader(os.Stdin)
	header, err := in.ReadString('\n')
	if err != nil {
		return err
	}
	var length int
	if _, err := fmt.Sscanf(header, "Content-Length: %d", &length); err != nil || length < 1 || length > 65536 {
		return fmt.Errorf("invalid fixture header")
	}
	if empty, err := in.ReadString('\n'); err != nil || strings.TrimSpace(empty) != "" {
		return fmt.Errorf("missing fixture separator")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(in, body); err != nil {
		return err
	}
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if json.Unmarshal(body, &request) != nil || request.Method != "models.list" || len(request.ID) == 0 {
		return fmt.Errorf("unexpected RPC method")
	}
	reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"models":[{"id":%q,"name":"Fixture"}]}}`, request.ID, modelID)
	_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(reply), reply)
	_, err = io.Copy(io.Discard, in)
	return err
}
