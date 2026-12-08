package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
)

func runRelayInput(args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println("Usage: cc-connect relay input info|read --task ID --file-id ID [--output -|NEW_FILE] [--offset N] [--length N]\nUse relay received TASK_ID to obtain this chat's authorized input manifest.")
		return nil
	}
	op := args[0]
	if op != "info" && op != "read" {
		return errors.New("input supports info and read")
	}
	fs := flag.NewFlagSet("relay input "+op, flag.ContinueOnError)
	task := fs.String("task", "", "Received task ID")
	id := fs.String("file-id", "", "File ID in the received task manifest")
	output := fs.String("output", "", "- for stdout or new file path")
	offset := fs.Int64("offset", 0, "Byte offset")
	length := fs.Int64("length", -1, "Byte length, omitted means through EOF")
	project := fs.String("from", os.Getenv("CC_PROJECT"), "Receiving project")
	session := fs.String("session-key", os.Getenv("CC_SESSION_KEY"), "Receiving session")
	dir := fs.String("data-dir", "", "Daemon data directory")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *task == "" || *id == "" || *project == "" || *session == "" {
		return errors.New("received task, input file ID, project and session are required")
	}
	if *offset < 0 || *length < -1 {
		return errors.New("invalid input byte range")
	}
	req := map[string]any{"operation": "input_info", "project": *project, "session_key": *session, "task_id": *task, "file_id": *id}
	if op == "info" {
		b, err := relayJSON(*dir, "/relay/files", req)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	if *output == "" {
		return errors.New("read requires --output - or a new output path")
	}
	if *output != "-" {
		if _, err := os.Lstat(*output); err == nil {
			return errors.New("output already exists")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	call := func(dir, endpoint string, payload any) ([]byte, error) {
		r := payload.(map[string]any)
		switch r["operation"] {
		case "share_capabilities":
			return []byte(`{"version":1}`), nil
		case "share_info", "share_open":
			r["operation"] = "input_info"
		case "share_read":
			r["operation"] = "input_read"
		}
		return relayJSON(dir, endpoint, r)
	}
	return readRelayShare(*dir, req, *id, *offset, *length, *output, os.Stdout, os.Stderr, call)
}
