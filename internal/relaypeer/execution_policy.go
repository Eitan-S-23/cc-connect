package relaypeer

// ExecutionPolicy is the effective receiver policy, including overlapping rules.
// It contains no conversation routes or user identities.
type ExecutionPolicy struct {
	Allowed bool   `json:"allowed"`
	Ceiling string `json:"ceiling,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func evaluateExecutionPolicy(grants []Scope, source, target, preset, bindingID string) ExecutionPolicy {
	allowed, bound, explicit, ceiling := false, bindingID == "", false, 3
	for _, grant := range grants {
		if !scopeMatches(grant, source, target) {
			continue
		}
		for _, operation := range grant.Operations {
			if operation != "submit" {
				continue
			}
			if grant.Deny {
				return ExecutionPolicy{Reason: "denied"}
			}
			if grant.BindingID != "" && grant.BindingID != bindingID {
				continue
			}
			bound = bound || grant.BindingID == bindingID
			allowed = true
			if grant.Preset != "" {
				explicit = true
				ceiling = min(ceiling, presetRank(grant.Preset))
			}
		}
	}
	if !allowed || !bound {
		return ExecutionPolicy{Reason: "missing"}
	}
	policy := ExecutionPolicy{Ceiling: map[int]string{1: "readonly", 2: "workspace", 3: "full"}[ceiling]}
	if presetRank(preset) == 0 || presetRank(preset) > ceiling || explicit && preset == "" {
		policy.Reason = "preset_mismatch"
		return policy
	}
	policy.Allowed = true
	return policy
}

func (s *Service) ExecutionPolicy(node, source, target, preset, bindingID string) ExecutionPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	peer, ok := s.state.Peers[node]
	if !ok || peer.Paused {
		return ExecutionPolicy{Reason: "peer_unavailable"}
	}
	return evaluateExecutionPolicy(peer.Grants, source, target, preset, bindingID)
}
