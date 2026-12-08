package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
		fmt.Println("Usage: cc-connect relay artifact export|get --task ID [--file PATH]\n       cc-connect relay share list|stat|read --to PROJECT@NODE --share NAME --path RELATIVE [--output NEW_FILE]")
		return
	}
	op := args[0]
	fs := flag.NewFlagSet("relay "+kind+" "+op, flag.ContinueOnError)
	task := fs.String("task", "", "Explicit task ID")
	path := fs.String("file", "", "Absolute artifact source file")
	relpath := fs.String("path", ".", "Path relative to the authorized share")
	target := fs.String("to", "", "Bound project@node")
	share := fs.String("share", "", "Authorized share name")
	output := fs.String("output", "", "New output file for share read")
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
	if kind == "artifact" {
		if *task == "" || op != "get" && op != "export" {
			relayFatal(errors.New("artifact requires export|get and --task"))
		}
		if op == "export" && !filepath.IsAbs(*path) {
			relayFatal(errors.New("export requires an absolute --file"))
		}
	} else {
		if *target == "" || *share == "" {
			relayFatal(errors.New("share requires --to and --share"))
		}
		if op != "list" && op != "stat" && op != "read" {
			relayFatal(errors.New("share supports list, stat, read"))
		}
		req["operation"] = "share_" + op
		req["target"] = *target
		req["share"] = *share
		req["path"] = *relpath
	}
	if kind == "share" && op == "read" {
		if *output == "" {
			relayFatal(errors.New("share read requires --output"))
		}
		// Download fixed bytes: opening the share first creates one immutable snapshot.
		req["operation"] = "share_open"
		b, err := relayJSON(*dir, "/relay/files", req)
		if err != nil {
			relayFatal(err)
		}
		var meta struct {
			ID, SHA256 string
			Size       int64
		}
		if err = json.Unmarshal(b, &meta); err != nil {
			relayFatal(err)
		}
		if meta.Size < 0 || meta.Size > 64<<20 {
			relayFatal(errors.New("share size limit"))
		}
		req["operation"] = "share_read"
		req["file_id"] = meta.ID
		var data bytes.Buffer
		for int64(data.Len()) < meta.Size {
			req["offset"] = data.Len()
			b, err = relayJSON(*dir, "/relay/files", req)
			if err != nil {
				relayFatal(err)
			}
			var chunk []byte
			if err = json.Unmarshal(b, &chunk); err != nil {
				relayFatal(err)
			}
			if len(chunk) == 0 || int64(data.Len()+len(chunk)) > meta.Size {
				relayFatal(errors.New("invalid share chunk"))
			}
			data.Write(chunk)
		}
		sum := sha256.Sum256(data.Bytes())
		if hex.EncodeToString(sum[:]) != meta.SHA256 {
			relayFatal(errors.New("share digest mismatch"))
		}
		if err = writeRelayOutput(*output, data.Bytes()); err != nil {
			relayFatal(err)
		}
		fmt.Println("Saved:", *output)
		return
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
