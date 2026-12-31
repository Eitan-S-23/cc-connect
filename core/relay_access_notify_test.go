package core

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/stretchr/testify/require"
)

func accessNoticeFixture(t *testing.T) (*liveFixture, relaypeer.Owner, map[string]*liveTestPlatform, []relayAccessTarget) {
	t.Helper()
	f := newLiveFixture(t)
	require.NoError(t, f.rm.ensurePeers())
	a, b := workflowOwners(f)
	platforms := map[string]*liveTestPlatform{"a": f.pa, "b": f.pb}
	owners := []relaypeer.Owner{b}
	for _, name := range []string{"c", "d"} {
		p := &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
		e := NewEngine(name, &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.SetAdminFrom("admin")
		e.SetRelayManager(f.rm)
		f.rm.RegisterEngine(name, e)
		t.Cleanup(e.cancel)
		owner := relaypeer.Owner{Project: name, Platform: "test", User: "admin", Session: "test:" + name + "-chat:admin"}
		e.sessions.GetOrCreateActive(owner.Session)
		owners = append(owners, owner)
		platforms[name] = p
	}
	for _, owner := range owners {
		require.NoError(t, f.rm.setManagedInstanceAdmin(owner, true))
	}
	require.NoError(t, f.rm.updateLive(func(s *relayLiveState) error {
		if s.InboxGenerations == nil {
			s.InboxGenerations = make(map[string]string)
		}
		for _, owner := range owners {
			s.Inboxes[owner.Project] = relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}
			s.InboxGenerations[owner.Project] = "generation-" + owner.Project
		}
		return nil
	}))
	return f, a, platforms, f.rm.accessNotificationTargets()
}

func TestRelayAccessLegacyRequestsDoNotBroadcast(t *testing.T) {
	f, a, platforms, targets := accessNoticeFixture(t)
	require.Len(t, targets, 3)
	require.NoError(t, f.rm.requestInstanceAccess(a, "administrator"))
	f.rm.deliverAccessNotices()
	for project, p := range platforms {
		require.Empty(t, p.getSent(), "legacy request must not guess recipients: %s", project)
	}
}

func TestRelayAccessNotificationsDoNotRequireModelConversation(t *testing.T) {
	f, a, platforms, targets := accessNoticeFixture(t)
	for _, target := range targets {
		f.rm.mu.RLock()
		engine := f.rm.engines[target.Owner.Project]
		f.rm.mu.RUnlock()
		engine.sessions.mu.Lock()
		delete(engine.sessions.activeSession, target.Owner.Session)
		engine.sessions.mu.Unlock()
	}
	require.Len(t, f.rm.accessNotificationTargets(), len(targets), "registered administrator inboxes must not require a model conversation")
	require.NoError(t, f.rm.createAccessRequest(a, "administrator", "inbox-only-request", targets[:1]))
	f.rm.deliverAccessNotices()
	require.Len(t, platforms[targets[0].Owner.Project].getSent(), 1)
	for _, target := range targets {
		f.rm.mu.RLock()
		engine := f.rm.engines[target.Owner.Project]
		f.rm.mu.RUnlock()
		require.Empty(t, engine.sessions.ActiveSessionID(target.Owner.Session), "notification delivery must not create a model conversation")
	}
}

func TestRelayAccessRequestReceiptSurvivesReceiverRevocation(t *testing.T) {
	f, a, _, targets := accessNoticeFixture(t)
	const id = "saved-access-request"
	require.NoError(t, f.rm.createAccessRequest(a, "administrator", id, targets[:1]))
	request := f.rm.access.Requests[id]
	require.NoError(t, f.rm.setManagedInstanceAdmin(targets[0].Owner, false))
	revision := f.rm.access.Revision
	require.NoError(t, f.rm.createAccessRequest(a, "administrator", id, targets[:1]), "a saved request is a receipt, not another admission")
	require.Equal(t, revision, f.rm.access.Revision, "duplicate confirmation must not invalidate approval forms")
	require.Equal(t, bindingValueSnapshot(request), bindingValueSnapshot(f.rm.access.Requests[id]))
	require.Len(t, f.rm.access.Requests, 1)
}

func TestRelayAccessConcurrentRequestAdmissionChangesRevisionOnce(t *testing.T) {
	f, a, _, targets := accessNoticeFixture(t)
	revision := f.rm.access.Revision
	var wg sync.WaitGroup
	for n := 0; n < 12; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.rm.createAccessRequest(a, "administrator", "concurrent-request", targets[:1]); err != nil {
				t.Errorf("confirm request: %v", err)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, revision+1, f.rm.access.Revision)
	require.Len(t, f.rm.access.Requests, 1)
}

func TestRelayAccessSelectedNotificationsAndOtherAdminApproval(t *testing.T) {
	for _, selected := range [][]int{{0}, {0, 2}} {
		t.Run(fmt.Sprint(selected), func(t *testing.T) {
			f, a, platforms, targets := accessNoticeFixture(t)
			card, err := f.a.accessNotificationCard(a, "administrator")
			require.NoError(t, err)
			form := providerFormFromCard(t, card)
			require.True(t, form.Fields[0].Multi)
			require.Empty(t, form.Fields[0].DefaultValue)
			require.Len(t, form.Fields[0].Options, 3)
			var ids []string
			for _, index := range selected {
				ids = append(ids, form.Fields[0].Options[index].Value)
			}
			saved, err := f.rm.saveBulkForm(a, &CardFormSubmission{ID: form.ID, Values: map[string]string{"items": strings.Join(ids, ",")}}, "bulk-preview")
			require.NoError(t, err)
			require.Empty(t, f.rm.access.Requests, "selection preview is not an access request")
			_, err = f.a.confirmBulk(a, saved.ID)
			require.NoError(t, err)
			_, err = f.a.confirmBulk(a, saved.ID)
			require.NoError(t, err)
			require.Len(t, f.rm.access.Requests, 1)
			require.False(t, f.rm.instanceAuthority(a), "selecting approvers must not grant access")
			request := f.rm.access.Requests[saved.ID]
			require.Len(t, request.Notify, len(selected))
			f.rm.deliverAccessNotices()
			f.rm.deliverAccessNotices()
			for index, target := range targets {
				want := 0
				if slices.Contains(selected, index) {
					want = 1
				}
				require.Len(t, platforms[target.Owner.Project].getSent(), want)
			}
			other := targets[1].Owner
			f.rm.mu.RLock()
			engine := f.rm.engines[other.Project]
			revision := strconv.FormatUint(f.rm.access.Revision, 10)
			f.rm.mu.RUnlock()
			pending, err := engine.accessFormCard(other, true)
			require.NoError(t, err)
			require.Len(t, providerFormFromCard(t, pending).Fields[0].Options, 1, "an unnotified admin must still see the request")
			principal := RelayInstanceAdmin{Project: a.Project, Platform: a.Platform, User: a.User}
			approval := relayBulkForm{ID: "approve-once", Kind: "requests", Owner: other, Batch: revision, Action: "approve", Selected: []string{request.ID}, Items: []relayBulkItem{{ID: request.ID, Snapshot: bindingValueSnapshot(request), Principal: &principal}}}
			require.NoError(t, f.rm.applyAccessForm(approval))
			require.NoError(t, f.rm.applyAccessForm(approval))
			require.True(t, f.rm.instanceAuthority(a))
			stale := approval
			stale.ID, stale.Owner = "second-approval", targets[0].Owner
			require.Error(t, f.rm.applyAccessForm(stale))
			f.rm.deliverAccessNotices()
			require.Len(t, platforms[a.Project].getSent(), 1, "result belongs to the requesting chat")
			require.Equal(t, "approved", f.rm.access.Requests[request.ID].State)
		})
	}
}

func TestRelayAccessNotificationRejectsChangedTargets(t *testing.T) {
	for _, change := range []string{"revoke", "inbox", "generation", "empty", "forged"} {
		t.Run(change, func(t *testing.T) {
			f, a, _, targets := accessNoticeFixture(t)
			card, err := f.a.accessNotificationCard(a, "administrator")
			require.NoError(t, err)
			form := providerFormFromCard(t, card)
			id := form.Fields[0].Options[0].Value
			if change == "empty" {
				id = ""
			}
			if change == "forged" {
				id = "not-offered"
			}
			saved, err := f.rm.saveBulkForm(a, &CardFormSubmission{ID: form.ID, Values: map[string]string{"items": id}}, "bulk-preview")
			if change == "empty" || change == "forged" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			target := targets[0]
			switch change {
			case "revoke":
				require.NoError(t, f.rm.setManagedInstanceAdmin(target.Owner, false))
			case "inbox":
				require.NoError(t, f.rm.updateLive(func(s *relayLiveState) error {
					inbox := s.Inboxes[target.Owner.Project]
					inbox.SessionKey = "test:other:admin"
					s.Inboxes[target.Owner.Project] = inbox
					return nil
				}))
			case "generation":
				require.NoError(t, f.rm.updateLive(func(s *relayLiveState) error { s.InboxGenerations[target.Owner.Project] = "replaced"; return nil }))
			}
			_, err = f.a.confirmBulk(a, saved.ID)
			require.Error(t, err)
			require.Empty(t, f.rm.access.Requests)
		})
	}
}

func TestRelayAccessChangedReceiverHasNoBroadcastFallback(t *testing.T) {
	f, a, platforms, targets := accessNoticeFixture(t)
	require.NoError(t, f.rm.createAccessRequest(a, "administrator", "selected-request", targets[:1]))
	require.NoError(t, f.rm.updateLive(func(s *relayLiveState) error { s.InboxGenerations[targets[0].Owner.Project] = "changed"; return nil }))
	f.rm.deliverAccessNotices()
	for _, p := range platforms {
		require.Empty(t, p.getSent())
	}
	require.Contains(t, f.a.accessCard(a).RenderText(), f.a.i18n.T("relay_access_notify_unavailable"))
}

func TestRelayAccessNotificationFormOwnerAndPagination(t *testing.T) {
	f, a, _, targets := accessNoticeFixture(t)
	var items []relayBulkItem
	for n := 0; n < 45; n++ {
		target := targets[0]
		items = append(items, relayBulkItem{ID: strconv.Itoa(n), Label: fmt.Sprint(n), Snapshot: bindingValueSnapshot(target), Notice: &target})
	}
	form, err := f.rm.newBulkForm(a, "access-notify", "administrator", items)
	require.NoError(t, err)
	sub := &CardFormSubmission{ID: form.ID + ":1", Values: map[string]string{"items": "0,39"}}
	_, err = f.rm.saveBulkForm(targets[0].Owner, sub, "bulk-next")
	require.Error(t, err)
	saved, err := f.rm.saveBulkForm(a, sub, "bulk-next")
	require.NoError(t, err)
	require.Equal(t, 1, saved.Page)
	sub.ID, sub.Values["items"] = form.ID+":2", "44"
	saved, err = f.rm.saveBulkForm(a, sub, "bulk-preview")
	require.NoError(t, err)
	require.Equal(t, []string{"0", "39", "44"}, saved.Selected)
	_, err = f.rm.saveBulkForm(a, sub, "bulk-preview")
	require.Error(t, err)
}

type accessFormTestPlatform struct {
	*liveTestPlatform
	cards chan *Card
}

func (*accessFormTestPlatform) SupportsCardForms() bool { return true }
func (p *accessFormTestPlatform) ReplyCard(_ context.Context, _ any, card *Card) error {
	p.cards <- card
	return nil
}
func (p *accessFormTestPlatform) SendCard(ctx context.Context, rc any, card *Card) error {
	return p.Send(ctx, rc, card.RenderText())
}

func TestCUJ_RelayAccessNotificationSelectionCreatesOneRequest(t *testing.T) {
	f, a, platforms, _ := accessNoticeFixture(t)
	p := &accessFormTestPlatform{liveTestPlatform: f.pa, cards: make(chan *Card, 10)}
	f.a.platforms = []Platform{p}
	msg := &Message{Platform: a.Platform, SessionKey: a.Session, UserID: a.User, ReplyCtx: liveTestContext{a.Session, true}, Content: "/relay manage access-request administrator"}
	f.a.ReceiveMessage(p, msg)
	form := providerFormFromCard(t, <-p.cards)
	require.Empty(t, f.rm.access.Requests)
	msg.Content = strings.TrimPrefix(form.Submit.Value, "cmd:")
	msg.Form = &CardFormSubmission{ID: form.ID, Values: map[string]string{"items": form.Fields[0].Options[0].Value}}
	f.a.ReceiveMessage(p, msg)
	preview := <-p.cards
	require.Empty(t, f.rm.access.Requests)
	msg.Content, msg.Form = "/relay manage bulk-confirm "+strings.Split(form.ID, ":")[0], nil
	require.Contains(t, preview.RenderText(), "b")
	f.a.ReceiveMessage(p, msg)
	require.Contains(t, (<-p.cards).RenderText(), f.a.i18n.T("relay_access_submitted"))
	f.rm.deliverAccessNotices()
	require.Len(t, platforms["b"].getSent(), 1)
	require.Empty(t, platforms["c"].getSent())
	require.Empty(t, platforms["d"].getSent())
	require.False(t, f.rm.instanceAuthority(a))
}
