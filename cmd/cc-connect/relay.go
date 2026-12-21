package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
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
	case "input":
		if err := runRelayInput(args[1:]); err != nil {
			relayFatal(err)
		}
	case "query", "stop", "pending", "ack", "received", "ask", "answer", "steer", "stop-tree", "reassign", "review":
		runRelayTask(args[0], args[1:])
	case "send":
		runRelaySend(args[1:])
	case "queue":
		runRelayQueue(args[1:])
	case "--help", "-h", "help":
		printRelayUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown relay subcommand: %s\n", args[0])
		printRelayUsage()
		os.Exit(1)
	}
}

func runRelaySend(args []string) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		printRelaySendUsage()
		return
	}
	request, err := parseRelayMessage(args, os.Stdin, os.Getenv)
	if err != nil {
		relayFatal(err)
	}
	sockPath := resolveSocketPath(request.DataDir)
	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: cc-connect is not running (socket not found: %s)\n", sockPath)
		os.Exit(1)
	}

	payload, _ := json.Marshal(request)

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
            --limit readonly|workspace|full narrows a live task's permissions
            --workspace <dir> selects a target-relative worktree under its configured root
  query     Read a durable result by task ID
  ask       Ask the source agent: ask TASK_ID "question"
  answer    Answer the current question: answer TASK_ID QUESTION_ID "answer"
  review    Decide a child request: review TASK_ID REVIEW_ID '{"Decision":"allow"}'
  steer     Supplement an active worker: steer TASK_ID "text"
  queue     Queue follow-ups or manage the current conversation's queue
  stop-tree Stop the specified task and its descendants
  reassign  Reassign a failed task: reassign TASK_ID NEW_TARGET "remaining work"
  received  Read the complete task and input manifest received in this chat
  pending   List unacknowledged tasks in the current source chat
  stop      Request cancellation of exactly one task
  ack       Acknowledge that the model has read a task result
  peer      Manage authenticated direct instance connections
  probe     Verify external WSS and pinned identity without browser cookies
  artifact  Export or retrieve immutable task artifacts
  input     Read an input attached to a task received in this chat
  share     List, stat or read an authorized remote directory

Run 'cc-connect relay <command> --help' for details.`)
}

func printRelaySendUsage() {
	fmt.Println(`Usage: cc-connect relay send [options] [<target_project> <message>]

Send a message to another bot and wait for the response.

Options:
  -f, --from <project>       Source project (auto-detected from CC_PROJECT env)
      --input <path>         Pre-upload an input file (repeatable)
      --async                Return after dispatch and resume the source on completion
      --limit <preset>       Narrow live execution to readonly, workspace or full
      --workspace <dir>      Use a directory relative to the target project's configured workspace
  -t, --to <project>         Target bot project name
  -s, --session-key <key>    Session key (auto-detected from CC_SESSION_KEY env)
  -m, --message <text>       Message to send
      --message-file <path> Read complete UTF-8 text from a file, or - for stdin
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
	var reference, text string
	if operation == "ask" || operation == "answer" || operation == "steer" || operation == "reassign" || operation == "review" {
		n := 2
		if operation == "answer" || operation == "reassign" || operation == "review" {
			n = 3
		}
		if len(args) < n {
			relayFatal(fmt.Errorf("missing task or message; see relay help"))
			return
		}
		if n == 3 {
			reference = args[1]
		}
		text = args[n-1]
		args = append([]string{args[0]}, args[n:]...)
	}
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
	deadline := time.Now().Add(10 * time.Minute)
	for {
		body, err := relayExchangePost(dataDir, map[string]string{"operation": operation, "from": from, "session_key": session, "task_id": id, "text": text, "reference": reference})
		if err != nil {
			relayFatal(err)
			return
		}
		if operation == "ask" || operation == "answer-status" {
			var result struct{ ID, Answer string }
			if json.Unmarshal(body, &result) != nil || result.ID == "" {
				relayFatal(fmt.Errorf("invalid question response"))
				return
			}
			if result.Answer == "" {
				if time.Now().After(deadline) {
					relayFatal(fmt.Errorf("question timed out"))
					return
				}
				operation, reference, text = "answer-status", result.ID, ""
				time.Sleep(2 * time.Second)
				continue
			}
		}
		fmt.Println(string(body))
		return
	}
}

func relayExchangePost(dataDir string, fields map[string]string) ([]byte, error) {
	payload, _ := json.Marshal(fields)
	resp, err := apiPost(resolveSocketPath(dataDir), "/relay/task", payload)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("relay: %s", strings.TrimSpace(string(body)))
	}
	return body, nil
}
