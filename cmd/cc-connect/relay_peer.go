package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func relayFatal(err error) { fmt.Fprintln(os.Stderr, "Error:", err); os.Exit(1) }
func relayJSON(dataDir, endpoint string, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	resp, err := apiPost(resolveSocketPath(dataDir), endpoint, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(string(b))
	}
	return b, nil
}
func runRelayPeer(args []string) {
	fs := flag.NewFlagSet("relay peer", flag.ContinueOnError)
	request := fs.String("request-file", "", "Protected JSON management request file (or - for stdin)")
	invitation := fs.String("invitation-file", "", "Read invitation from file; never pass a secret in arguments")
	output := fs.String("output", "", "Save response; required for invite (invitation is saved as plain text)")
	dir := fs.String("data-dir", "", "Daemon data directory")
	if err := fs.Parse(args); err != nil {
		return
	}
	if *request == "" {
		fs.Usage()
		return
	}
	var r io.Reader
	if *request == "-" {
		r = io.LimitReader(os.Stdin, 32<<10)
	} else {
		f, err := os.Open(*request)
		if err != nil {
			relayFatal(err)
		}
		defer func() { _ = f.Close() }()
		r = io.LimitReader(f, 32<<10)
	}
	var req map[string]any
	if err := json.NewDecoder(r).Decode(&req); err != nil {
		relayFatal(errors.New("invalid management request JSON"))
	}
	if *invitation != "" {
		b, err := os.ReadFile(*invitation)
		if err != nil {
			relayFatal(err)
		}
		req["invitation"] = string(bytes.TrimSpace(b))
	}
	if req["operation"] == "invite" && *output == "" {
		relayFatal(errors.New("invite requires --output; secrets are not printed"))
	}
	b, err := relayJSON(*dir, "/relay/peer", req)
	if err != nil {
		relayFatal(err)
	}
	if *output != "" {
		if req["operation"] == "invite" {
			var secret string
			if err = json.Unmarshal(b, &secret); err != nil {
				relayFatal(err)
			}
			b = []byte(secret)
		}
		if err = writeRelayOutput(*output, b); err != nil {
			relayFatal(err)
		}
		fmt.Println("Saved:", *output)
	} else {
		fmt.Println(string(b))
	}
}
func writeRelayOutput(path string, b []byte) error {
	// Refuse replacement or following an existing symlink; user chooses a new path.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err = f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}
func runRelayFiles(kind string, args []string) {
	if kind == "share" {
		if err := runRelayShare(args, os.Stdout, os.Stderr, relayJSON); err != nil {
			relayFatal(err)
		}
		return
	}
	if len(args) == 0 {
		fmt.Println("Usage: cc-connect relay artifact export|get --task ID [--file PATH]\n       cc-connect relay share --help")
		return
	}
	op := args[0]
	fs := flag.NewFlagSet("relay "+kind+" "+op, flag.ContinueOnError)
	task := fs.String("task", "", "Explicit task ID")
	path := fs.String("file", "", "Absolute artifact source file")
	project := fs.String("from", os.Getenv("CC_PROJECT"), "Local project")
	session := fs.String("session-key", os.Getenv("CC_SESSION_KEY"), "Local session")
	dir := fs.String("data-dir", "", "Daemon data directory")
	if err := fs.Parse(args[1:]); err != nil {
		return
	}
	if *project == "" || *session == "" {
		relayFatal(errors.New("source project and session required"))
	}
	req := map[string]any{"project": *project, "session_key": *session, "task_id": *task, "operation": op, "path": *path}
	if kind != "artifact" || *task == "" || op != "get" && op != "export" {
		relayFatal(errors.New("artifact requires export|get and --task"))
	}
	if op == "export" && !filepath.IsAbs(*path) {
		relayFatal(errors.New("export requires an absolute --file"))
	}
	b, err := relayJSON(*dir, "/relay/files", req)
	if err != nil {
		relayFatal(err)
	}
	fmt.Println(string(b))
}

// Probe runs from an external client without involving its live daemon, browser
// cookies, platform credentials or cloud login. It does not consume the invite.
func runRelayProbe(args []string) {
	fs := flag.NewFlagSet("relay probe", flag.ContinueOnError)
	file := fs.String("invitation-file", "", "Protected invitation file")
	if err := fs.Parse(args); err != nil {
		return
	}
	if *file == "" {
		fs.Usage()
		return
	}
	b, err := os.ReadFile(*file)
	if err != nil {
		relayFatal(err)
	}
	dir, err := os.MkdirTemp("", "cc-connect-relay-probe-")
	if err != nil {
		relayFatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	journal, err := relaytask.Open(dir)
	if err != nil {
		relayFatal(err)
	}
	defer func() { _ = journal.Close() }()
	peer, err := relaypeer.New(journal, nil)
	if err != nil {
		relayFatal(err)
	}
	defer func() { _ = peer.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	invite, err := peer.Probe(ctx, string(bytes.TrimSpace(b)))
	if err != nil {
		relayFatal(err)
	}
	out, _ := json.Marshal(map[string]any{"node": invite.Node, "url": invite.URL, "wss": "verified_from_this_client", "invitation_consumed": false, "browser_cookies": false})
	fmt.Println(string(out))
}
