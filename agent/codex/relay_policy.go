package codex

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

type relaySandboxPolicy struct {
	Type                string   `json:"type"`
	NetworkAccess       any      `json:"networkAccess"`
	WritableRoots       []string `json:"writableRoots"`
	ExcludeSlashTmp     bool     `json:"excludeSlashTmp"`
	ExcludeTmpdirEnvVar bool     `json:"excludeTmpdirEnvVar"`
}

func (s *appServerSession) validateRelaySandbox(approval any, policy relaySandboxPolicy, cwd string) error {
	if s.mode != "relay-readonly" && s.mode != "relay-workspace" {
		return nil
	}
	expected := "readOnly"
	if s.mode == "relay-workspace" {
		expected = "workspaceWrite"
	}
	if approval != "never" || policy.Type != expected || policy.NetworkAccess != nil && policy.NetworkAccess != false {
		return fmt.Errorf("codex: receiver did not confirm the isolated execution policy (approval_never=%t sandbox_type_matches=%t network_disabled=%t; expected=%s)", approval == "never", policy.Type == expected, policy.NetworkAccess == nil || policy.NetworkAccess == false, expected)
	}
	root, err := filepath.EvalSymlinks(s.workDir)
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(cwd)
	if err != nil || actual != root {
		return errors.New("codex: receiver changed the isolated workspace")
	}
	if expected == "workspaceWrite" && (!policy.ExcludeSlashTmp || !policy.ExcludeTmpdirEnvVar) {
		return errors.New("codex: receiver retained writable paths outside the workspace")
	}
	for _, writable := range policy.WritableRoots {
		path, err := filepath.EvalSymlinks(writable)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.New("codex: receiver granted an outside writable root")
		}
	}
	return nil
}
