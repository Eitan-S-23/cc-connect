package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const relayQueueUsage = `Usage: cc-connect relay queue list
       cc-connect relay queue add TASK_ID REQUEST_ID "follow-up text"
       cc-connect relay queue pause|resume|first|remove QUEUE_ID

Uses the current CC_PROJECT, CC_SESSION_KEY and CC_DATA_DIR. Reuse the same
request ID and message when retrying an add. Only running live tasks accept adds.`

var errRelayQueueUsage = errors.New("invalid relay queue arguments; see cc-connect relay queue --help")

func parseRelayQueue(args []string, getenv func(string) string) (map[string]string, error) {
	if len(args) == 0 {
		return nil, errRelayQueueUsage
	}
	fields := map[string]string{"from": getenv("CC_PROJECT"), "session_key": getenv("CC_SESSION_KEY"), "operation": "queue-" + args[0]}
	if fields["from"] == "" || fields["session_key"] == "" {
		return nil, errors.New("current CC Connect project and session required")
	}
	for _, a := range args {
		if strings.TrimSpace(a) == "" {
			return nil, errRelayQueueUsage
		}
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return nil, errRelayQueueUsage
		}
	case "add":
		if len(args) != 4 {
			return nil, errRelayQueueUsage
		}
		fields["task_id"], fields["reference"], fields["text"] = args[1], args[2], args[3]
	case "pause", "resume", "remove", "first":
		if len(args) != 2 {
			return nil, errRelayQueueUsage
		}
		fields["task_id"] = args[1]
	default:
		return nil, errRelayQueueUsage
	}
	return fields, nil
}

func runRelayQueue(args []string) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(relayQueueUsage)
		return
	}
	fields, err := parseRelayQueue(args, os.Getenv)
	if err != nil {
		relayFatal(err)
		return
	}
	body, err := relayExchangePost("", fields)
	if err != nil {
		relayFatal(err)
		return
	}
	fmt.Println(string(body))
}
