package relaypeer

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"
)

// Edits are scoped to one rule. Unrelated permissions are never replaced.
func (s *Service) EditGrants(node string, changes []Scope, remove bool, authorize func([]Scope) error) error {
	return s.editGrants(node, changes, remove, nil, authorize)
}

// EditGrantsAt checks the card snapshot under the same lock as the journal write.
func (s *Service) EditGrantsAt(expected Peer, changes []Scope, remove bool, authorize func([]Scope) error) error {
	return s.editGrants(expected.Node, changes, remove, &expected, authorize)
}

func (s *Service) editGrants(node string, changes []Scope, remove bool, expected *Peer, authorize func([]Scope) error) error {
	if err := ValidateScopes(changes); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.state.Peers[node]
	if !ok {
		return errors.New("relay: unknown peer")
	}
	if expected != nil && (expected.Generation != p.Generation || expected.PermissionVersion != p.PermissionVersion) {
		return errors.New("relay: stale selection")
	}
	if err := authorize(changes); err != nil {
		return err
	}
	grants := append([]Scope(nil), p.Grants...)
	for _, change := range changes {
		// Replaying an unchanged grant must not invalidate outstanding previews.
		if !remove && slices.ContainsFunc(grants, func(g Scope) bool { return reflect.DeepEqual(g, change) }) {
			continue
		}
		var next []Scope
		broader := false
		for _, old := range grants {
			if old.Instance && !change.Instance && scopeMatches(old, change.Source, change.Target) {
				broader = true
			}
			if old.Source != change.Source || old.Target != change.Target || old.Instance != change.Instance || old.BindingID != change.BindingID {
				next = append(next, old)
			}
		}
		if !remove {
			next = append(next, change)
		} else if broader && change.BindingID == "" {
			change.Deny = true
			change.Operations = []string{"submit", "query", "stop", "input", "artifact", "read", "request"}
			next = append(next, change)
		}
		grants = next
	}
	if len(grants) > 256 {
		return errors.New("relay: project permission limit reached")
	}
	// Removing and later restoring a limit must not revive an earlier exception.
	for i, grant := range grants {
		if grant.ReviewedLimits != "" && grant.ReviewedLimits != limitFingerprint(grants, grant.Source, grant.Target) {
			grants[i].ReviewedLimits = ""
		}
	}
	if reflect.DeepEqual(p.Grants, grants) {
		return nil
	}
	p.Grants = grants
	p.PermissionVersion++
	next := s.cloneLocked()
	next.Peers[node] = p
	return s.saveLocked(next)
}

func (s *Service) PairRequest(id string) (Invitation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.state.Invites[id]
	i.Secret = ""
	if i.State == "pending" && time.Now().Unix() >= i.ApprovalExpires {
		i.State = "expired"
	}
	return i, ok
}

// PairNotices returns only public request state, including a pending request's
// true deadline. Delivery receipts live separately from invitation credentials.
func (s *Service) PairNotices() []Invitation {
	s.mu.Lock()
	defer s.mu.Unlock()
	var requests []Invitation
	for _, i := range s.state.Invites {
		if i.State == "open" || i.State == "" || i.Applicant == "" {
			continue
		}
		if i.FinishedAt != 0 && time.Now().Unix()-i.FinishedAt > int64((7*24*time.Hour)/time.Second) {
			continue
		}
		if i.State == "pending" && time.Now().Unix() >= i.ApprovalExpires {
			i.State = "expired"
		}
		i.Secret = ""
		requests = append(requests, i)
	}
	return requests
}

func (s *Service) PairDeadline(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expires := s.state.OutboundExpires[id]; expires != 0 {
		return time.Unix(expires, 0)
	}
	return time.Now().Add(30 * time.Minute)
}

func (s *Service) PeerRequests(node string) []Invitation {
	s.mu.Lock()
	defer s.mu.Unlock()
	var requests []Invitation
	for _, i := range s.state.Invites {
		if i.Applicant == node && i.State == "approved" {
			i.Secret = ""
			requests = append(requests, i)
		}
	}
	return requests
}

func (s *Service) EndPair(id, state, reason string, authorize func(Owner, []Scope) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.state.Invites[id]
	if !ok {
		return stateError("request_not_found")
	}
	if err := authorize(i.Owner, i.Request); err != nil {
		return err
	}
	if i.State == state {
		return nil
	}
	if i.State != "pending" && i.State != "open" {
		return stateError(i.State)
	}
	if state != "cancelled" && state != "failed" && state != "rejected" {
		return stateError("invalid_decision")
	}
	i.State, i.Reason, i.Secret, i.FinishedAt = state, reason, "", time.Now().Unix()
	next := s.cloneLocked()
	next.Invites[id] = i
	return s.saveLocked(next)
}

func (s *Service) CancelPair(ctx context.Context, i Invite) (string, error) {
	ws, result, err := s.clientHandshake(ctx, i.URL, i.Node, authentication{Mode: "cancel", Invite: i.ID}, "")
	if err != nil {
		return "", err
	}
	_ = ws.Close()
	if result.State == "cancelled" || result.State == "rejected" || result.State == "expired" {
		if err := s.retireOutbound(i.ID); err != nil {
			return "", err
		}
	}
	return result.State, nil
}
