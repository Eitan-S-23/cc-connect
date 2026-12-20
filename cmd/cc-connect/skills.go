package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

const skillsUsage = `Usage: cc-connect skills get cc-connect
       cc-connect skills get relay [--reference delegation|worker|queue|permissions|recovery]
       cc-connect skills status|refresh [--project NAME] [--data-dir DIR]

get reads the shipped guide offline. status shows startup/last refresh results;
refresh checks and repairs managed files without overwriting custom skills.
Defaults to CC_PROJECT or all projects outside a chat.`

var errSkillsUsage = errors.New("invalid skills arguments; see cc-connect skills --help")

func runSkills(args []string) {
	text, err := skillsCommand(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	fmt.Println(strings.TrimSpace(text))
}

func skillsCommand(args []string) (string, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		return skillsUsage, nil
	}
	switch args[0] {
	case "get":
		if len(args) == 2 {
			return core.SkillGuide(args[1], "")
		}
		if len(args) == 4 && args[2] == "--reference" && args[3] != "" {
			return core.SkillGuide(args[1], args[3])
		}
	case "status", "refresh":
		project, data := os.Getenv("CC_PROJECT"), ""
		for i := 1; i < len(args); i += 2 {
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", errSkillsUsage
			}
			switch args[i] {
			case "--project":
				project = args[i+1]
			case "--data-dir":
				data = args[i+1]
			default:
				return "", errSkillsUsage
			}
		}
		payload, _ := json.Marshal(map[string]any{"project": project, "refresh": args[0] == "refresh"})
		resp, err := apiPost(resolveSocketPath(data), "/skills/managed", payload)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", err
		}
		if resp.StatusCode != http.StatusOK {
			return "", errors.New(strings.TrimSpace(string(b)))
		}
		return string(b), nil
	}
	return "", errSkillsUsage
}
