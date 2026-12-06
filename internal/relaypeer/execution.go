package relaypeer

import "errors"

func presetRank(preset string) int {
	switch preset {
	case "readonly":
		return 1
	case "workspace":
		return 2
	case "", "full":
		return 3
	default:
		return 0
	}
}

func (s *Service) checkExecutionLocked(node, source, target, preset, bindingID string) error {
	p, ok := s.state.Peers[node]
	if !ok || p.Paused {
		return errors.New("relay: peer unavailable or revoked")
	}
	allowed, ceiling, explicit := false, 3, false
	bound := bindingID == ""
	for _, grant := range p.Grants {
		if !scopeMatches(grant, source, target) {
			continue
		}
		for _, op := range grant.Operations {
			if op != "submit" {
				continue
			}
			if grant.Deny {
				return errors.New("relay: project operation explicitly denied")
			}
			if grant.BindingID != "" && grant.BindingID != bindingID {
				continue
			}
			if grant.BindingID == bindingID {
				bound = true
			}
			allowed = true
			if grant.Preset != "" {
				explicit = true
				ceiling = min(ceiling, presetRank(grant.Preset))
			}
		}
	}
	if !allowed || !bound || presetRank(preset) == 0 || presetRank(preset) > ceiling || explicit && preset == "" {
		return errors.New("relay: execution preset is not authorized")
	}
	return nil
}

func (s *Service) CheckExecution(node, source, target, preset string) error {
	return s.CheckBindingExecution(node, source, target, preset, "")
}

func (s *Service) CheckBindingExecution(node, source, target, preset, bindingID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkExecutionLocked(node, source, target, preset, bindingID)
}

func (s *Service) GuardExecution(c *Connection, source, target, preset string, fn func() error) error {
	return s.GuardBindingExecution(c, source, target, preset, "", fn)
}

func (s *Service) GuardBindingExecution(c *Connection, source, target, preset, bindingID string, fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil || s.conns[c.Node] != c || c.epoch == 0 {
		return errors.New("relay: stale connection")
	}
	if err := s.checkExecutionLocked(c.Node, source, target, preset, bindingID); err != nil {
		return err
	}
	return fn()
}

// InstallBindingGrant adds only this approved relationship. A permission change
// after approval invalidates the snapshot, including remove/add ABA changes.
func (s *Service) InstallBindingGrant(node, generation string, version uint64, scope Scope, authorize func([]Scope) error) error {
	if scope.BindingID == "" || scope.Instance || scope.Deny || scope.Preset == "" {
		return errors.New("relay: invalid binding grant")
	}
	if err := ValidateScopes([]Scope{scope}); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.state.Peers[node]
	if !ok || p.Paused || p.Generation != generation {
		return errors.New("relay: binding connection changed")
	}
	if err := authorize([]Scope{scope}); err != nil {
		return err
	}
	for _, g := range p.Grants {
		if g.BindingID == scope.BindingID {
			return s.checkExecutionLocked(node, scope.Source, scope.Target, scope.Preset, scope.BindingID)
		}
	}
	if p.PermissionVersion != version {
		return errors.New("relay: permissions changed; approve the current request again")
	}
	// Adding a scoped grant must not circumvent an existing deny or ceiling.
	for _, g := range p.Grants {
		if g.BindingID != "" || !scopeMatches(g, scope.Source, scope.Target) {
			continue
		}
		for _, op := range g.Operations {
			if op == "submit" && (g.Deny || g.Preset != "" && presetRank(scope.Preset) > presetRank(g.Preset)) {
				return errors.New("relay: existing project rule denies the requested execution preset")
			}
		}
	}
	if len(p.Grants) >= 256 {
		return errors.New("relay: project permission limit reached")
	}
	p.Grants = append(p.Grants, scope)
	next := s.cloneLocked()
	next.Peers[node] = p
	return s.saveLocked(next)
}

func (s *Service) RemoveBindingGrant(node, generation, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.state.Peers[node]
	if !ok || p.Generation != generation {
		return nil
	}
	next := s.cloneLocked()
	grants := make([]Scope, 0, len(p.Grants))
	for _, grant := range p.Grants {
		if grant.BindingID != id {
			grants = append(grants, grant)
		}
	}
	if len(grants) == len(p.Grants) {
		return nil
	}
	p.Grants = grants
	p.PermissionVersion++
	next.Peers[node] = p
	return s.saveLocked(next)
}
