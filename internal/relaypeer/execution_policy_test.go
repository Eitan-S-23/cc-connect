package relaypeer

import "testing"

func TestExecutionPolicyMatchesExecutorWithOverlappingCeilings(t *testing.T) {
	bound := Scope{Source: "a", Target: "b", Operations: []string{"submit"}, Preset: "full", BindingID: "original"}
	ceiling := Scope{Source: "a", Target: "b", Operations: []string{"submit"}, Preset: "workspace"}
	deny := Scope{Source: "a", Target: "b", Operations: []string{"submit"}, Deny: true}
	other := bound
	other.BindingID, other.Preset = "other", "readonly"
	for _, tc := range []struct {
		name, preset, id, reason, ceiling string
		grants                            []Scope
		allowed                           bool
	}{
		{"exact", "full", "original", "", "full", []Scope{bound}, true},
		{"reused_request", "full", "new-request", "missing", "", []Scope{bound}, false},
		{"workspace_ceiling", "full", "original", "preset_mismatch", "workspace", []Scope{bound, ceiling}, false},
		{"narrower_execution", "workspace", "original", "", "workspace", []Scope{bound, ceiling}, true},
		{"other_binding_ignored", "full", "original", "", "full", []Scope{bound, other}, true},
		{"deny_wins", "full", "original", "denied", "", []Scope{bound, deny}, false},
		{"legacy_without_preset", "", "", "", "full", []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}}, true},
		{"explicit_requires_preset", "", "original", "preset_mismatch", "full", []Scope{bound}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{state: persistent{Peers: map[string]Peer{"peer": {Grants: tc.grants}}}}
			policy := s.ExecutionPolicy("peer", "a", "b", tc.preset, tc.id)
			if policy.Allowed != tc.allowed || policy.Reason != tc.reason || policy.Ceiling != tc.ceiling {
				t.Fatalf("effective policy=%+v, want %+v", policy, tc)
			}
			if err := s.CheckBindingExecution("peer", "a", "b", tc.preset, tc.id); (err == nil) != policy.Allowed {
				t.Fatalf("display/executor disagree: %+v %v", policy, err)
			}
		})
	}
}
