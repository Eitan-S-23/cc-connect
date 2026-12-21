package codex

import (
	"strings"
	"testing"
)

func TestRelayCodexRejectsIgnoredOrBroaderSandboxBeforeAnyTurn(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"relay-readonly", "relay-workspace"} {
		s := &appServerSession{mode: mode, workDir: dir}
		kind := "readOnly"
		if mode == "relay-workspace" {
			kind = "workspaceWrite"
		}
		valid := relaySandboxPolicy{Type: kind, ExcludeSlashTmp: true, ExcludeTmpdirEnvVar: true}
		if err := s.validateRelaySandbox("never", valid, dir); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []relaySandboxPolicy{{}, {Type: "dangerFullAccess"}, {Type: kind, NetworkAccess: true}, {Type: kind, WritableRoots: []string{t.TempDir()}}} {
			if err := s.validateRelaySandbox("never", invalid, dir); err == nil {
				t.Fatal("broader or ignored sandbox accepted", mode, invalid)
			}
		}
		if err := s.validateRelaySandbox("on-request", valid, dir); err == nil {
			t.Fatal("escalating approval policy accepted")
		}
		if err := s.validateRelaySandbox("never", valid, t.TempDir()); err == nil {
			t.Fatal("different workspace accepted")
		}
	}
}

func TestRelayCodexPolicyDiagnosticIdentifiesMismatchWithoutRawResponse(t *testing.T) {
	s := &appServerSession{mode: "relay-workspace", workDir: t.TempDir()}
	err := s.validateRelaySandbox("never", relaySandboxPolicy{Type: "readOnly", NetworkAccess: false}, s.workDir)
	if err == nil || !strings.Contains(err.Error(), "sandbox_type_matches=false") || !strings.Contains(err.Error(), "approval_never=true") {
		t.Fatal("sandbox downgrade was not distinguished from approval failure", err)
	}
	err = s.validateRelaySandbox("private-response", relaySandboxPolicy{Type: "workspaceWrite", NetworkAccess: "private-network-response"}, s.workDir)
	if err == nil || !strings.Contains(err.Error(), "network_disabled=false") || strings.Contains(err.Error(), "private-") {
		t.Fatal("diagnostic exposed raw response data or lost the network mismatch", err)
	}
}
