package relaypeer

import (
	"errors"
	"time"
)

func (s *Service) RenamePeer(node, alias string) error {
	alias = NormalizeAlias(alias)
	if !ValidAlias(alias) {
		return errors.New("relay: invalid peer alias")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.state.Peers[node]
	if !ok {
		return errors.New("relay: unknown peer")
	}
	for id, other := range s.state.Peers {
		if id != node && other.Alias == alias {
			return errors.New("relay: peer alias already used")
		}
	}
	next := s.cloneLocked()
	p.Alias = alias
	next.Peers[node] = p
	return s.saveLocked(next)
}

func (s *Service) PausePeer(node string, paused bool) error {
	s.mu.Lock()
	p, ok := s.state.Peers[node]
	if !ok {
		s.mu.Unlock()
		return errors.New("relay: unknown peer")
	}
	next := s.cloneLocked()
	p.Paused = paused
	next.Peers[node] = p
	err := s.saveLocked(next)
	s.mu.Unlock()
	if err == nil && !paused && p.Dial {
		s.StartDial(node)
	}
	return err
}

// Unpair commits revocation before closing the authenticated connection.
// History is retained; existing invitation IDs cannot recreate this peer.
func (s *Service) Unpair(node string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	delete(next.Peers, node)
	if next.RetiredInvites == nil {
		next.RetiredInvites = map[string]map[string]bool{}
	}
	retired := map[string]bool{}
	for id := range next.RetiredInvites[node] {
		retired[id] = true
	}
	for id := range next.Outbound {
		retired[id] = true
	}
	for id, invite := range next.Invites {
		retired[id] = true
		if invite.Applicant == node {
			invite.State, invite.Reason, invite.FinishedAt = "cancelled", "peer_unpaired", time.Now().Unix()
			next.Invites[id] = invite
		}
	}
	next.RetiredInvites[node] = retired
	if err := s.saveLocked(next); err != nil {
		return err
	}
	if c := s.conns[node]; c != nil {
		delete(s.conns, node)
		c.close()
	}
	return nil
}
