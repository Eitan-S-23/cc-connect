package relaypeer

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

type BindingReview struct {
	Node, Generation, Source, Target, BindingID, Preset, Fingerprint string
	Version                                                          uint64
}

func limitFingerprint(grants []Scope, source, target string) string {
	var limits []Scope
	for _, g := range grants {
		if g.BindingID == "" && scopeMatches(g, source, target) && slices.Contains(g.Operations, "submit") {
			limits = append(limits, g)
		}
	}
	b, _ := json.Marshal(limits)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func ReviewSnapshot(peer Peer, g Scope) BindingReview {
	return BindingReview{Node: peer.Node, Generation: peer.Generation, Source: g.Source, Target: g.Target, BindingID: g.BindingID, Preset: g.Preset, Version: peer.PermissionVersion, Fingerprint: limitFingerprint(peer.Grants, g.Source, g.Target)}
}

// Apply the entire selection in one peer_state transaction. Never edit a
// shared grant: other directions and future rule changes retain their limits.
func (s *Service) ReviewBindings(items []BindingReview, preset string, revoke, instanceAdmin bool) error {
	if len(items) == 0 || !revoke && (presetRank(preset) == 0 || preset == "") {
		return errors.New("relay: invalid binding review")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	changed := map[string]bool{}
	for _, item := range items {
		p, ok := next.Peers[item.Node]
		if !ok || p.Paused || item.BindingID == "" {
			return errors.New("relay: binding unavailable")
		}
		idx := slices.IndexFunc(p.Grants, func(g Scope) bool { return g.BindingID == item.BindingID })
		if idx < 0 || item != ReviewSnapshot(p, p.Grants[idx]) {
			return errors.New("relay: binding changed; refresh before confirming")
		}
		g := p.Grants[idx]
		if g.Instance || g.Deny || !slices.Contains(g.Operations, "submit") {
			return errors.New("relay: invalid binding grant")
		}
		if revoke {
			p.Grants = slices.Delete(p.Grants, idx, idx+1)
		} else {
			for _, limit := range p.Grants {
				if limit.BindingID != "" || !scopeMatches(limit, g.Source, g.Target) || !slices.Contains(limit.Operations, "submit") {
					continue
				}
				if limit.Deny || limit.Instance && !instanceAdmin && presetRank(preset) > presetRank(limit.Preset) {
					return errors.New("relay: explicit deny or instance administrator required")
				}
			}
			g.Preset, g.ReviewedLimits = preset, item.Fingerprint
			p.Grants[idx] = g
		}
		next.Peers[item.Node] = p
		changed[item.Node] = true
	}
	for node := range changed {
		p := next.Peers[node]
		p.PermissionVersion++
		next.Peers[node] = p
	}
	return s.saveLocked(next)
}
