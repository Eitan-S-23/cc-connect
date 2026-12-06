package relaypeer

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"
)

func (s *Service) activeOutboundLocked(node string) string {
	var ids []string
	for id, peer := range s.state.OutboundNodes {
		if peer == node && !s.state.OutboundTerminal[id] && s.state.OutboundExpires[id] > time.Now().Unix() {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

func (s *Service) rememberOutbound(i Invite, scopes []Scope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, paired := s.state.Peers[i.Node]; paired || s.state.RetiredInvites[i.Node][i.ID] {
		return stateError("already_paired")
	}
	next := s.cloneLocked()
	if next.Outbound == nil {
		next.Outbound = map[string][]Scope{}
	}
	if next.OutboundNodes == nil {
		next.OutboundNodes = map[string]string{}
	}
	if next.OutboundExpires == nil {
		next.OutboundExpires = map[string]int64{}
	}
	if old, ok := next.Outbound[i.ID]; ok && !samePairScopes(old, scopes) {
		return stateError("scope_mismatch")
	}
	if id := s.activeOutboundLocked(i.Node); id != "" && id != i.ID {
		return stateError("concurrent_outgoing")
	}
	if len(next.Outbound) >= 512 {
		return errors.New("relay: outgoing request history limit reached")
	}
	next.Outbound[i.ID], next.OutboundNodes[i.ID] = scopes, i.Node
	if next.OutboundExpires[i.ID] == 0 {
		next.OutboundExpires[i.ID] = time.Now().Add(30 * time.Minute).Unix()
	}
	return s.saveLocked(next)
}

func (s *Service) retireOutbound(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	if next.OutboundTerminal == nil {
		next.OutboundTerminal = map[string]bool{}
	}
	next.OutboundTerminal[id] = true
	return s.saveLocked(next)
}

func samePairScopes(left, right []Scope) bool {
	normalize := func(scopes []Scope) []string {
		var out []string
		for _, scope := range scopes {
			scope.Operations = slices.Clone(scope.Operations)
			sort.Strings(scope.Operations)
			scope.Sources = slices.Clone(scope.Sources)
			sort.Strings(scope.Sources)
			scope.Targets = slices.Clone(scope.Targets)
			sort.Strings(scope.Targets)
			b, _ := json.Marshal(scope)
			out = append(out, string(b))
		}
		sort.Strings(out)
		return out
	}
	return slices.Equal(normalize(left), normalize(right))
}
