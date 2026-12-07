package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type bindingNoticeGroup struct {
	owner   relaypeer.Owner
	pending bool
}

func (rm *RelayManager) bindingNoticeOwner(ref relayProjectRef, approved *relaypeer.Owner) (relaypeer.Owner, bool) {
	if ref.Node != rm.tasks.Node {
		return relaypeer.Owner{}, false
	}
	if approved != nil {
		return *approved, true
	}
	project := rm.localProject(ref.Project)
	rm.mu.RLock()
	inbox, ok := rm.live.Inboxes[project]
	rm.mu.RUnlock()
	if !ok {
		return relaypeer.Owner{}, false
	}
	return relaypeer.Owner{Project: project, Platform: inbox.Platform, Session: inbox.SessionKey, User: inbox.UserID}, true
}

func (rm *RelayManager) deliverBindingNotices() {
	if !rm.managementNoticeMu.TryLock() {
		return
	}
	defer rm.managementNoticeMu.Unlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return
	}
	groups := map[string]bindingNoticeGroup{}
	for _, edge := range state.Edges {
		if edge.State == "preview" {
			continue
		}
		for _, role := range []struct {
			ref   relayProjectRef
			owner *relaypeer.Owner
		}{{edge.Intent.Source, edge.SourceOwner}, {edge.Intent.Target, edge.TargetOwner}} {
			if !managedEdgeTerminal(edge.State) && (edge.Intent.Source.Node == rm.tasks.Node && !edge.ReuseChecked || role.ref == edge.Intent.Target && edge.Intent.Source.Node != rm.tasks.Node && edge.Origin == rm.tasks.Node && !edge.TargetRequested) {
				continue
			}
			owner, ok := rm.bindingNoticeOwner(role.ref, role.owner)
			if !ok {
				continue
			}
			b, _ := json.Marshal(struct {
				Batch string
				Owner relaypeer.Owner
			}{edge.Intent.Batch, owner})
			key := fmt.Sprintf("%x", sha256.Sum256(b))
			group := groups[key]
			group.owner = owner
			group.pending = group.pending || !managedEdgeTerminal(edge.State)
			groups[key] = group
		}
	}
	var keys []string
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ctx, cancel := context.WithTimeout(rm.taskCtx, 8*time.Second)
	defer cancel()
	count := 0
	for _, key := range keys {
		if count >= 8 || ctx.Err() != nil {
			return
		}
		group := groups[key]
		phase := "done"
		if group.pending {
			phase = "pending"
		}
		receipt := state.Notices[key]
		if receipt.State == "done" && phase == "pending" {
			continue
		}
		if receipt.State != phase {
			receipt = pairNoticeReceipt{State: phase}
		}
		if receipt.Sent || receipt.Attempts >= 5 || time.Now().Before(receipt.Next) {
			continue
		}
		if rm.authorizeLocalProject(group.owner.Platform, group.owner.User, group.owner.Project) != nil {
			continue
		}
		rm.mu.RLock()
		engine := rm.engines[group.owner.Project]
		rm.mu.RUnlock()
		platform := engine.platformForName(group.owner.Platform)
		route, ok := platform.(ReplyContextReconstructor)
		if !ok {
			continue
		}
		reply, err := route.ReconstructReplyCtx(group.owner.Session)
		if err != nil {
			continue
		}
		receipt.Attempts++
		receipt.Updated = time.Now()
		receipt.Next = time.Now().Add(time.Duration(1<<receipt.Attempts) * 5 * time.Second)
		if err := rm.updateManagement(func(s *relayManagementState) error {
			s.Notices[key] = receipt
			for id, old := range s.Notices {
				if time.Since(old.Updated) > 7*24*time.Hour {
					delete(s.Notices, id)
				}
			}
			return nil
		}); err != nil {
			continue
		}
		count++
		card := NewCard().Title(engine.i18n.T("relay_batch"), "blue").Note(engine.i18n.T(MsgKey("relay_notice_" + phase))).ButtonsEqual(DefaultBtn(engine.i18n.T("relay_approvals"), "cmd:/relay manage approvals")).ButtonsEqual(DefaultBtn(engine.i18n.T("relay_drafts"), "cmd:/relay manage drafts")).Build()
		sendCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		if sender, ok := platform.(CardSender); ok {
			err = sender.SendCard(sendCtx, reply, card)
		} else {
			err = platform.Send(sendCtx, reply, card.RenderText())
		}
		stop()
		if err == nil {
			receipt.Sent = true
			_ = rm.updateManagement(func(s *relayManagementState) error {
				if s.Notices[key].State == phase {
					s.Notices[key] = receipt
				}
				return nil
			})
		}
	}
}
