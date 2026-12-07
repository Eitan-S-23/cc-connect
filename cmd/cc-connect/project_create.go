package main

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

func wireProjectCreation(rm *core.RelayManager, dataDir string, management *core.ManagementServer, port int) error {
	localURL := ""
	if management != nil {
		localURL = fmt.Sprintf("http://127.0.0.1:%d/api/v1/setup/project-batch", port)
	}
	err := rm.SetProjectCreation(core.ProjectCreationCallbacks{
		Options: func(agent string) (projectcreate.Options, error) {
			return config.ProjectCreationOptions(dataDir, agent)
		},
		Preview: func(plan projectcreate.Plan) (projectcreate.Plan, error) {
			plan, err := config.PreviewProjectCreation(dataDir, plan)
			if err != nil {
				return plan, err
			}
			for _, item := range plan.Items {
				if !slices.Contains(core.ListRegisteredAgents(), item.Agent) {
					return plan, errors.New("agent not included in this release")
				}
				opts, err := config.ProjectCreationAgentOptions(item)
				if err != nil {
					return plan, err
				}
				if item.Agent == "reasonix" {
					continue // This adapter connects to the independently configured service.
				}
				defaultCommand := item.Agent
				switch item.Agent {
				case "claudecode":
					defaultCommand = "claude"
				case "antigravity":
					defaultCommand = "agy"
				case "cursor":
					defaultCommand = "agent"
				case "qoder":
					defaultCommand = "qodercli"
				case "acp":
					defaultCommand = ""
				}
				command, _ := core.ParseCmdOpts(opts, defaultCommand)
				if _, err := exec.LookPath(command); err != nil {
					return plan, projectcreate.ErrAgent
				}
			}
			return plan, nil
		},
		Apply: func(id string, item projectcreate.Spec, credentials projectcreate.Credentials) error {
			return config.ApplyProjectCreation(dataDir, id, item, credentials)
		},
	}, nil, localURL)
	if err == nil && management != nil {
		management.SetProjectCreationHandler(rm.ProjectCreationHandler())
	}
	return err
}
