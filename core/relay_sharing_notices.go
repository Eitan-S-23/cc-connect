package core

import (
	"context"
	"sort"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (rm *RelayManager) sharingNoticeOwners(request relaySharingRequest) []relaypeer.Owner {
	owners := map[relaypeer.Owner]bool{}
	for project, state := range request.States {
		if state != "pending" {
			continue
		}
		owner, ok := rm.bindingNoticeOwner(relayProjectRef{Node: rm.tasks.Node, Project: project}, nil)
		if ok && rm.sharingAuthority(owner, project, request.Intent.Scope) == nil {
			owners[owner] = true
		}
	}
	if request.Intent.Scope == "instance" {
		rm.mu.RLock()
		admins := append(append([]RelayInstanceAdmin{}, rm.instanceAdmins...), rm.managedInstanceAdmins...)
		rm.mu.RUnlock()
		for _, admin := range admins {
			owner, ok := rm.bindingNoticeOwner(relayProjectRef{Node: rm.tasks.Node, Project: admin.Project}, nil)
			if ok && owner.Platform == admin.Platform && owner.User == admin.User && rm.instanceAuthority(owner) {
				owners[owner] = true
			}
		}
	}
	var out []relaypeer.Owner
	for owner := range owners {
		out = append(out, owner)
	}
	sort.Slice(out, func(i, j int) bool { return bindingNoticeKey(out[i], "") < bindingNoticeKey(out[j], "") })
	return out
}

func (rm *RelayManager) deliverSharingNotices() {
	if !rm.managementNoticeMu.TryLock() {
		return
	}
	defer rm.managementNoticeMu.Unlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(rm.taskCtx, 8*time.Second)
	defer cancel()
	count := 0
	for id, request := range state.ShareRequests {
		if request.Canonical != "" {
			continue
		}
		if time.Now().After(request.Intent.Expires) || sharingAggregate(request.States) != "pending" {
			continue
		}
		for _, owner := range rm.sharingNoticeOwners(request) {
			if count >= 4 || ctx.Err() != nil {
				return
			}
			key := bindingNoticeKey(owner, "")
			receipt := request.Notice[key]
			if receipt.Sent || receipt.Attempts >= 4 || time.Now().Before(receipt.Next) || !receipt.FirstAttempt.IsZero() && time.Since(receipt.FirstAttempt) > 30*time.Minute {
				continue
			}
			rm.mu.RLock()
			engine := rm.engines[owner.Project]
			rm.mu.RUnlock()
			if engine == nil {
				continue
			}
			p := engine.platformForName(owner.Platform)
			route, ok := p.(ReplyContextReconstructor)
			if !ok {
				continue
			}
			rc, err := route.ReconstructReplyCtx(owner.Session)
			if err != nil {
				continue
			}
			if receipt.DeliveryID == "" {
				receipt.DeliveryID = relaytask.NewID()
			}
			if receipt.FirstAttempt.IsZero() {
				receipt.FirstAttempt = time.Now()
			}
			receipt.Attempts++
			receipt.Next = time.Now().Add(time.Duration(1<<receipt.Attempts) * 5 * time.Second)
			receipt.Updated = time.Now()
			if err := rm.updateManagement(func(s *relayManagementState) error {
				r := s.ShareRequests[id]
				r.Notice[key] = receipt
				s.ShareRequests[id] = r
				return nil
			}); err != nil {
				continue
			}
			card := NewCard().Title(engine.i18n.T("sharing_review"), "blue").Note(engine.i18n.T("sharing_help")).ButtonsEqual(PrimaryBtn(engine.i18n.T("sharing_review"), "cmd:/relay manage share-request "+id)).Build()
			count++
			if sender, ok := p.(DurableCardSender); ok {
				receipt.MessageID, err = sender.SendOrUpdateCard(ctx, rc, receipt.MessageID, receipt.DeliveryID, card)
			} else if sender, ok := p.(CardSender); ok {
				err = sender.SendCard(ctx, rc, card)
			} else {
				err = p.Send(ctx, rc, card.RenderText())
			}
			if err == nil {
				receipt.Sent = true
				_ = rm.updateManagement(func(s *relayManagementState) error {
					r := s.ShareRequests[id]
					r.Notice[key] = receipt
					s.ShareRequests[id] = r
					return nil
				})
			}
		}
	}
}
