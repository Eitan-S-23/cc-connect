package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

type relayMessageRequest struct {
	Limit      string   `json:"limit,omitempty"`
	Workspace  string   `json:"workspace,omitempty"`
	Async      bool     `json:"async,omitempty"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	SessionKey string   `json:"session_key"`
	Message    string   `json:"message"`
	Inputs     []string `json:"input_paths,omitempty"`
	DataDir    string   `json:"-"`
}

func parseRelayMessage(args []string, stdin io.Reader, getenv func(string) string) (relayMessageRequest, error) {
	req := relayMessageRequest{From: getenv("CC_PROJECT"), SessionKey: getenv("CC_SESSION_KEY")}
	var positional []string
	messageSet, fileSet := false, false
	messageFile := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--async" {
			req.Async = true
			continue
		}
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		if i+1 >= len(args) {
			return req, fmt.Errorf("%s requires a value", arg)
		}
		i++
		value := args[i]
		switch arg {
		case "--from", "-f":
			req.From = value
		case "--to", "-t":
			req.To = value
		case "--session-key", "--session", "-s":
			req.SessionKey = value
		case "--data-dir":
			req.DataDir = value
		case "--input":
			req.Inputs = append(req.Inputs, value)
		case "--limit":
			if req.Limit != "" || value != "readonly" && value != "workspace" && value != "full" {
				return req, errors.New("specify --limit readonly|workspace|full once")
			}
			req.Limit = value
		case "--workspace":
			if req.Workspace != "" {
				return req, errors.New("specify --workspace once")
			}
			req.Workspace = value
		case "--message", "-m":
			if messageSet || fileSet {
				return req, errors.New("use one message source")
			}
			req.Message, messageSet = value, true
		case "--message-file":
			if messageSet || fileSet {
				return req, errors.New("use one message source")
			}
			messageFile, fileSet = value, true
		default:
			return req, fmt.Errorf("unknown option %s; use --message-file - for text with shell-sensitive characters", arg)
		}
	}
	if (messageSet || fileSet) && len(positional) > 0 {
		return req, errors.New("unexpected text after an explicit message; possible broken shell quoting; nothing was sent; use --message-file or --message-file -")
	}
	if fileSet {
		reader := stdin
		if messageFile != "-" {
			f, err := os.Open(messageFile)
			if err != nil {
				return req, err
			}
			defer func() { _ = f.Close() }()
			reader = f
		}
		b, err := io.ReadAll(io.LimitReader(reader, (32<<10)+1))
		if err != nil {
			return req, err
		}
		if len(b) > 32<<10 {
			return req, errors.New("message exceeds 32 KiB; send an input attachment with a short instruction")
		}
		req.Message = string(b)
	} else if !messageSet && len(positional) > 0 {
		if req.To == "" {
			req.To, positional = positional[0], positional[1:]
		}
		req.Message = strings.Join(positional, " ")
	}
	if req.From == "" || req.SessionKey == "" || req.To == "" || strings.TrimSpace(req.Message) == "" {
		return req, errors.New("source project, session, target and nonempty message are required")
	}
	if !utf8.ValidString(req.Message) {
		return req, errors.New("message must be valid UTF-8")
	}
	encoded, err := json.Marshal(req.Message)
	if err != nil || len(encoded) > 32<<10 {
		return req, errors.New("encoded message exceeds the 32 KiB wire limit; send an input attachment with a short instruction")
	}
	return req, nil
}
