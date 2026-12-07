package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayAccessRequest struct {
	ID, Role, State string
	Owner           relaypeer.Owner
	DecidedBy       relaypeer.Owner
	Created         time.Time
}

type relayAccessState struct {
	Revision uint64
	Admins   []RelayInstanceAdmin
	Readers  []RelayInstanceAdmin
	Revoked  []RelayInstanceAdmin
	Requests map[string]relayAccessRequest
	Applied  map[string]bool
}

func (rm *RelayManager) directoryAuthority(owner relaypeer.Owner) bool {
	if rm.instanceAuthority(owner) {
		return true
	}
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	principal := RelayInstanceAdmin{Project: owner.Project, Platform: owner.Platform, User: owner.User}
	e := rm.engines[owner.Project]
	return slices.Contains(rm.access.Readers, principal) && e != nil && e.platformForName(owner.Platform) != nil && e.isAdmin(owner.User) && !e.relayCommandDisabled("bind", owner.User) && !e.relayCommandDisabled("relay", owner.User)
}

// One durable record publishes grants, revocations and request decisions together.
func (rm *RelayManager) updateAccess(change func(*relayAccessState) error) error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	encoded, err := json.Marshal(rm.access)
	if err != nil {
		return err
	}
	var next relayAccessState
	if err = json.Unmarshal(encoded, &next); err != nil {
		return err
	}
	if next.Revision == 0 {
		next.Admins = append([]RelayInstanceAdmin(nil), rm.managedInstanceAdmins...)
	}
	if next.Requests == nil {
		next.Requests = map[string]relayAccessRequest{}
	}
	if next.Applied == nil {
		next.Applied = map[string]bool{}
	}
	if err = change(&next); err != nil {
		return err
	}
	if len(next.Requests) > 256 || len(next.Applied) > 2048 {
		return errors.New("relay: instance access history limit reached")
	}
	next.Revision++
	if err = rm.tasks.SetMeta("instance_access", next); err != nil {
		return err
	}
	rm.access, rm.managedInstanceAdmins = next, next.Admins
	return nil
}

func setAccessRole(s *relayAccessState, principal RelayInstanceAdmin, role string, enabled bool) {
	if role == "directory" {
		s.Readers = slices.DeleteFunc(s.Readers, func(p RelayInstanceAdmin) bool { return p == principal })
		if enabled {
			s.Readers = append(s.Readers, principal)
		}
		return
	}
	s.Admins = slices.DeleteFunc(s.Admins, func(p RelayInstanceAdmin) bool { return p == principal })
	s.Revoked = slices.DeleteFunc(s.Revoked, func(p RelayInstanceAdmin) bool { return p == principal })
	if enabled {
		s.Admins = append(s.Admins, principal)
	} else {
		s.Revoked = append(s.Revoked, principal)
	}
}

func (rm *RelayManager) accessCandidates(platform string) []RelayInstanceAdmin {
	rm.mu.RLock()
	engines := make([]*Engine, 0, len(rm.engines))
	for _, e := range rm.engines {
		engines = append(engines, e)
	}
	rm.mu.RUnlock()
	var result []RelayInstanceAdmin
	for _, e := range engines {
		if e.platformForName(platform) == nil {
			continue
		}
		e.userRolesMu.RLock()
		admins := e.adminFrom
		e.userRolesMu.RUnlock()
		for _, user := range strings.Split(admins, ",") {
			user = strings.TrimSpace(user)
			if user == "" || user == "*" || e.relayCommandDisabled("relay", user) || e.relayCommandDisabled("bind", user) {
				continue
			}
			p := RelayInstanceAdmin{Project: e.name, Platform: platform, User: user}
			if !slices.Contains(result, p) {
				result = append(result, p)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Project != result[j].Project {
			return result[i].Project < result[j].Project
		}
		return result[i].User < result[j].User
	})
	return result
}

func (rm *RelayManager) requestInstanceAccess(owner relaypeer.Owner, role string) error {
	if !slices.Contains([]string{"directory", "administrator"}, role) {
		return errors.New("relay: unknown instance role")
	}
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return err
	}
	return rm.updateAccess(func(s *relayAccessState) error {
		for _, request := range s.Requests {
			if request.Owner == owner && request.Role == role && request.State == "pending" {
				return nil
			}
		}
		request := relayAccessRequest{ID: relaytask.NewID(), Owner: owner, Role: role, State: "pending", Created: time.Now()}
		s.Requests[request.ID] = request
		return nil
	})
}

func (rm *RelayManager) applyAccessForm(f relayBulkForm) error {
	if !rm.instanceAuthority(f.Owner) {
		return errors.New("relay: instance administrator required")
	}
	candidates := rm.accessCandidates(f.Owner.Platform)
	return rm.updateAccess(func(s *relayAccessState) error {
		if !rm.instanceAuthorityLocked(f.Owner) {
			return errors.New("relay: instance administrator revoked")
		}
		if s.Applied[f.ID] {
			return nil
		}
		if strconv.FormatUint(s.Revision, 10) != f.Batch {
			return errors.New("relay: access changed; refresh before confirming")
		}
		for _, item := range f.Items {
			if !slices.Contains(f.Selected, item.ID) {
				continue
			}
			if item.Principal == nil || !slices.Contains(candidates, *item.Principal) {
				return errors.New("relay: project administrator changed")
			}
			principal := *item.Principal
			engine := rm.engines[principal.Project]
			if engine == nil || !engine.isAdmin(principal.User) || engine.platformForName(principal.Platform) == nil || engine.relayCommandDisabled("relay", principal.User) || engine.relayCommandDisabled("bind", principal.User) {
				return errors.New("relay: project administrator changed")
			}
			if f.Kind == "requests" {
				request, ok := s.Requests[item.ID]
				if !ok || request.State != "pending" || bindingValueSnapshot(request) != item.Snapshot {
					return errors.New("relay: request changed")
				}
				request.State, request.DecidedBy = "rejected", f.Owner
				if f.Action == "approve" {
					setAccessRole(s, principal, request.Role, true)
					request.State = "approved"
				}
				s.Requests[item.ID] = request
			} else {
				setAccessRole(s, principal, f.Value, f.Action == "grant")
			}
		}
		remaining := false
		for _, principal := range append(append([]RelayInstanceAdmin{}, rm.instanceAdmins...), s.Admins...) {
			if !slices.Contains(s.Revoked, principal) && slices.Contains(candidates, principal) {
				remaining = true
			}
		}
		if !remaining {
			return errors.New("relay: keep at least one active instance administrator")
		}
		s.Applied[f.ID] = true
		return nil
	})
}

func (rm *RelayManager) deliverAccessNotices() {
	if !rm.managementNoticeMu.TryLock() {
		return
	}
	defer rm.managementNoticeMu.Unlock()
	rm.mu.RLock()
	var requests []relayAccessRequest
	for _, r := range rm.access.Requests {
		requests = append(requests, r)
	}
	var admins []relaypeer.Owner
	for project, inbox := range rm.live.Inboxes {
		owner := relaypeer.Owner{Project: project, Platform: inbox.Platform, Session: inbox.SessionKey, User: inbox.UserID}
		if rm.instanceAuthorityLocked(owner) {
			admins = append(admins, owner)
		}
	}
	rm.mu.RUnlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return
	}
	count := 0
	for _, request := range requests {
		if time.Since(request.Created) > 24*time.Hour {
			continue
		}
		owners := []relaypeer.Owner{request.Owner}
		if request.State == "pending" {
			owners = admins
		}
		for _, owner := range owners {
			if count >= 8 {
				return
			}
			key := "access:" + bindingValueSnapshot(struct {
				ID, State string
				Owner     relaypeer.Owner
			}{request.ID, request.State, owner})
			receipt := state.Notices[key]
			if receipt.Sent || receipt.Attempts >= 5 || time.Now().Before(receipt.Next) || rm.authorizeManagementRoute(owner) != nil {
				continue
			}
			rm.mu.RLock()
			engine := rm.engines[owner.Project]
			rm.mu.RUnlock()
			platform := engine.platformForName(owner.Platform)
			rc, ok := platform.(ReplyContextReconstructor)
			if !ok {
				continue
			}
			reply, err := rc.ReconstructReplyCtx(owner.Session)
			if err != nil {
				continue
			}
			receipt.Attempts++
			receipt.Updated = time.Now()
			receipt.Next = time.Now().Add(time.Duration(1<<receipt.Attempts) * 5 * time.Second)
			if err = rm.updateManagement(func(s *relayManagementState) error { s.Notices[key] = receipt; return nil }); err != nil {
				continue
			}
			count++
			card := NewCard().Title(engine.i18n.T("relay_access_requests"), "blue").Markdown(request.Owner.Project + " · " + engine.i18n.T(MsgKey("relay_"+request.Role)) + " · " + engine.i18n.T(MsgKey("relay_access_"+request.State))).ButtonsEqual(DefaultBtn(engine.i18n.T("relay_access"), "cmd:/relay manage access")).Build()
			ctx, cancel := context.WithTimeout(rm.taskCtx, 2*time.Second)
			if sender, ok := platform.(CardSender); ok {
				err = sender.SendCard(ctx, reply, card)
			} else {
				err = platform.Send(ctx, reply, card.RenderText())
			}
			cancel()
			if err == nil {
				receipt.Sent = true
				_ = rm.updateManagement(func(s *relayManagementState) error { s.Notices[key] = receipt; return nil })
			}
		}
	}
}
