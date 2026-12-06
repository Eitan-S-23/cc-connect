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

func (s *Service) checkExecutionLocked(node, source, target, preset string) error {
	p, ok := s.state.Peers[node]
	if !ok || p.Paused {
		return errors.New("relay: peer unavailable or revoked")
	}
	allowed, ceiling, explicit := false, 3, false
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
			allowed = true
			if grant.Preset != "" {
				explicit = true
				ceiling = min(ceiling, presetRank(grant.Preset))
			}
		}
	}
	if !allowed || presetRank(preset) == 0 || presetRank(preset) > ceiling || explicit && preset == "" {
		return errors.New("relay: execution preset is not authorized")
	}
	return nil
}

func (s *Service) CheckExecution(node, source, target, preset string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkExecutionLocked(node, source, target, preset)
}

func (s *Service) GuardExecution(c *Connection, source, target, preset string, fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil || s.conns[c.Node] != c || c.epoch == 0 {
		return errors.New("relay: stale connection")
	}
	if err := s.checkExecutionLocked(c.Node, source, target, preset); err != nil {
		return err
	}
	return fn()
}
