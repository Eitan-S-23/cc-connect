package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

func runRelay(args []string) {
	if len(args) == 0 {
		printRelayUsage()
		return
	}
	switch args[0] {
	case "probe":
		runRelayProbe(args[1:])
	case "peer":
		runRelayPeer(args[1:])
	case "artifact", "share":
		runRelayFiles(args[0], args[1:])
	case "query", "stop", "pending", "ack":
		runRelayTask(args[0], args[1:])
	case "send":
		runRelaySend(args[1:])
	case "--help", "-h", "help":
		printRelayUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown relay subcommand: %s\n", args[0])
		printRelayUsage()
		os.Exit(1)
	}
}

func runRelaySend(args []string) {
	var from, to, sessionKey, message, dataDir string

	var positional, inputs []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--input":
			if i+1 >= len(args) {
				relayFatal(fmt.Errorf("--input requires a path"))
			}
			i++
			inputs = append(inputs, args[i])
		case "--from", "-f":
			if i+1 < len(args) {
				i++
				from = args[i]
			}
		case "--to", "-t":
			if i+1 < len(args) {
				i++
				to = args[i]
			}
		case "--session-key", "--session", "-s":
			if i+1 < len(args) {
				i++
				sessionKey = args[i]
			}
		case "--message", "-m":
			if i+1 < len(args) {
				i++
				message = args[i]
			}
		case "--data-dir":
			if i+1 < len(args) {
				i++
				dataDir = args[i]
			}
		case "--help", "-h":
			printRelaySendUsage()
			return
		default:
			positional = append(positional, args[i])
		}
	}

	if from == "" {
		from = os.Getenv("CC_PROJECT")
	}
	if sessionKey == "" {
		sessionKey = os.Getenv("CC_SESSION_KEY")
	}
	if message == "" && len(positional) > 0 {
		if to == "" && len(positional) >= 2 {
			to = positional[0]
			message = strings.Join(positional[1:], " ")
		} else {
			message = strings.Join(positional, " ")
		}
	}

	if to == "" || message == "" {
		fmt.Fprintln(os.Stderr, "Error: target project (--to) and message are required")
		printRelaySendUsage()
		os.Exit(1)
	}
	if sessionKey == "" {
		fmt.Fprintln(os.Stderr, "Error: session key is required (set CC_SESSION_KEY or use --session-key)")
		os.Exit(1)
	}

	sockPath := resolveSocketPath(dataDir)
	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: cc-connect is not running (socket not found: %s)\n", sockPath)
		os.Exit(1)
	}

	payload, _ := json.Marshal(map[string]any{
		"input_paths": inputs,
		"from":        from,
		"to":          to,
		"session_key": sessionKey,
		"message":     message,
	})

	resp, err := apiPost(sockPath, "/relay/send", payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "Error: %s\n", strings.TrimSpace(string(body)))
		os.Exit(1)
	}

	var result struct {
		Response string `json:"response"`
		TaskID   string `json:"task_id"`
		State    string `json:"state"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: decode response: %v\n", err)
		os.Exit(1)
	}
	if result.TaskID != "" {
		fmt.Printf("Task %s [%s]\n", result.TaskID, result.State)
	}
	fmt.Print(result.Response)
}

func printRelayUsage() {
	fmt.Println(`Usage: cc-connect relay <command> [options]

Commands:
  send      Send a message to another bot via relay
  query     Read a durable result by task ID
  pending   List unacknowledged tasks in the current source chat
  stop      Request cancellation of exactly one task
  ack       Acknowledge that the model has read a task result
  peer      Manage authenticated direct instance connections
  probe     Verify external WSS and pinned identity without browser cookies
  artifact  Export or retrieve immutable task artifacts
  share     List, stat or read an authorized remote directory

Run 'cc-connect relay <command> --help' for details.`)
}

func printRelaySendUsage() {
	fmt.Println(`Usage: cc-connect relay send [options] [<target_project> <message>]

Send a message to another bot and wait for the response.

Options:
  -f, --from <project>       Source project (auto-detected from CC_PROJECT env)
      --input <path>         Pre-upload an input file (repeatable)
  -t, --to <project>         Target bot project name
  -s, --session-key <key>    Session key (auto-detected from CC_SESSION_KEY env)
  -m, --message <text>       Message to send
      --data-dir <path>      Data directory (default: ~/.cc-connect)
  -h, --help                 Show this help

Examples:
  cc-connect relay send --to claude-bot "What's the weather today?"
  cc-connect relay send claude-bot What is the weather today`)
}

func runRelayTask(operation string, args []string) {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("Usage: cc-connect relay " + operation + " [TASK_ID] [--from PROJECT] [--session-key KEY] [--data-dir DIR]")
		return
	}
	var id, dataDir string
	from, session := os.Getenv("CC_PROJECT"), os.Getenv("CC_SESSION_KEY")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--data-dir", "--from", "--session-key", "--task":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "Error: option requires a value")
				os.Exit(1)
			}
			flag := args[i]
			i++
			switch flag {
			case "--data-dir":
				dataDir = args[i]
			case "--from":
				from = args[i]
			case "--session-key":
				session = args[i]
			case "--task":
				id = args[i]
			}
		default:
			if id != "" {
				fmt.Fprintln(os.Stderr, "Error: unexpected argument")
				os.Exit(1)
			}
			id = args[i]
		}
	}
	if from == "" || session == "" || (id == "" && operation != "pending") {
		fmt.Fprintln(os.Stderr, "Error: source project, session and task ID are required (pending needs no ID)")
		os.Exit(1)
	}
	payload, _ := json.Marshal(map[string]string{"operation": operation, "from": from, "session_key": session, "task_id": id})
	resp, err := apiPost(resolveSocketPath(dataDir), "/relay/task", payload)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "Error:", string(body))
		os.Exit(1)
	}
	fmt.Println(string(body))
}
