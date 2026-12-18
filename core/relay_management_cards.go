package core

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (e *Engine) relayHomeCard(owner relaypeer.Owner) *Card {
	cb := NewCard().Title(e.i18n.T("relay_home"), "blue").ButtonsEqual(PrimaryBtn(e.i18n.T("relay_collaborate"), "cmd:/relay manage compose"))
	for _, item := range []struct {
		label  MsgKey
		action string
	}{{"relay_tasks", "tasks"}, {"relay_queue", "queue"}, {"relay_agents", "agents"}, {"sharing_title", "share-home"}, {"relay_settings", "settings"}} {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(item.label), "cmd:/relay manage "+item.action))
	}
	state, err := e.relayManager.managementSnapshot()
	if err != nil {
		return cb.Note(e.relayPairError(err)).Build()
	}
	pending, drafts := len(e.approvalItems(owner, state, "")), 0
	for _, invite := range e.relayManager.peers.Pending() {
		if invite.Owner == owner {
			pending++
		}
	}
	if entries, err := e.relayDraftEntries(owner); err == nil {
		drafts = len(entries)
	}
	if pending > 0 {
		cb.ButtonsEqual(DefaultBtn(fmt.Sprintf("%s (%d)", e.i18n.T("relay_approvals"), pending), "cmd:/relay manage approvals"))
	}
	if drafts > 0 {
		cb.ButtonsEqual(DefaultBtn(fmt.Sprintf("%s (%d)", e.i18n.T("relay_drafts"), drafts), "cmd:/relay manage drafts"))
	}
	if !e.relayManager.LiveEnabled() {
		cb.Note(e.i18n.T("relay_enable_hint")).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_enable"), "cmd:/relay on"))
	}
	return cb.Build()
}

func (e *Engine) relaySettingsCard(owner relaypeer.Owner) *Card {
	cb := NewCard().Title(e.i18n.T("relay_settings"), "blue").ButtonsEqual(DefaultBtn(e.i18n.T("relay_instances"), "cmd:/relay manage instances")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_bindings"), "cmd:/relay manage bindings"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_approvals"), "cmd:/relay manage approvals")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_drafts"), "cmd:/relay manage drafts"))
	if setup, err := e.relayManager.prepareRelaySetup(owner); err == nil {
		cb.Note(e.i18n.T("relay_setup_help")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_setup_inject"), "cmd:/relay manage setup-inject "+setup.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_setup_view"), "cmd:/relay manage setup-view "+setup.ID))
	} else {
		cb.Note(e.i18n.T("relay_setup_no_session"))
	}
	e.relayManager.mu.RLock()
	_, hasInbox := e.relayManager.live.Inboxes[owner.Project]
	e.relayManager.mu.RUnlock()
	if !hasInbox {
		cb.Note(e.i18n.T("relay_inbox_missing_here")).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_inbox_confirm_button"), "cmd:/relay manage inbox-check"))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
}

func (e *Engine) canApproveEdge(owner relaypeer.Owner, edge relayManagedEdge) bool {
	if managedEdgeTerminal(edge.State) || edge.State == "preview" || !time.Now().Before(edge.Intent.Expires) {
		return false
	}
	return e.edgeRoleReady(owner, edge)
}

func (e *Engine) projectRefLabel(ref relayProjectRef) string {
	if ref.Node == e.relayManager.tasks.Node {
		return ref.Project + "@" + e.i18n.T("relay_local")
	}
	return ref.Project + "@" + e.relayManager.peerDisplayName(ref.Node)
}

func (e *Engine) bindingBatchCard(id string, owner relaypeer.Owner, selectedPage ...int) (*Card, error) {
	state, err := e.relayManager.managementSnapshot()
	if err != nil {
		return nil, err
	}
	b, ok := state.Batches[id]
	if !ok || b.Owner != owner {
		return nil, errors.New("relay: batch owner mismatch")
	}
	ready, reconciling := 0, false
	for _, id := range b.Edges {
		if state.Edges[id].State == "ready" && !state.Edges[id].CommitPending {
			ready++
		}
		edge := state.Edges[id]
		reconciling = reconciling || edge.CancelPending || edge.CommitPending || edge.GrantCleanupPending || edge.SourceCleanupPending
	}
	cb := NewCard().Title(e.i18n.T("relay_batch"), "blue").Markdown(e.i18n.Tf("relay_batch_summary", len(b.Members), len(b.Edges), ready)).Note(e.i18n.T("relay_batch_scope"))
	for _, retained := range b.Retained {
		cb.Markdown(e.i18n.T("relay_retain_binding") + " · " + e.projectRefLabel(retained.Target))
	}
	for _, removal := range b.Removals {
		cb.Markdown(e.i18n.T("relay_remove_binding") + " · " + e.projectRefLabel(removal.Target))
	}
	for _, toggle := range b.Toggles {
		if toggle.Operation != "" {
			decision := "allow"
			if toggle.Denied {
				decision = "deny"
			}
			cb.Markdown(e.projectRefLabel(toggle.Before.Target) + " -> " + e.i18n.T(MsgKey("relay_operation_"+toggle.Operation)) + ": " + e.i18n.T(MsgKey("relay_decision_"+decision)))
			if toggle.Operation == "read" && !toggle.Denied {
				cb.Note(e.i18n.T("relay_read_requires_share"))
			}
			continue
		}
		permission := "relay_full"
		if toggle.Disabled {
			permission = "relay_blocked"
		}
		cb.Markdown(e.projectRefLabel(toggle.Before.Target) + " -> " + e.i18n.T(MsgKey(permission)))
	}
	if len(b.Removals) > 0 {
		cb.Note(e.i18n.T("relay_remove_scope"))
	}
	page, pages := 0, max(1, (len(b.Edges)+14)/15)
	if len(selectedPage) > 0 {
		page = min(max(0, selectedPage[0]), pages-1)
	}
	for _, id := range b.Edges[min(len(b.Edges), page*15):min(len(b.Edges), (page+1)*15)] {
		edge := state.Edges[id]
		status := e.i18n.T("relay_pending_both")
		if edge.CancelPending {
			status = e.i18n.T("relay_cancel_unconfirmed")
		} else if edge.CommitPending || edge.GrantCleanupPending || edge.SourceCleanupPending {
			status = e.i18n.T("relay_sync_pending")
		} else if edge.State == "ready" {
			status = e.i18n.T("relay_ready")
			if edge.Reused {
				status = e.i18n.T("relay_reused")
			}
		} else if managedEdgeTerminal(edge.State) {
			status = relayStateText(e.i18n, edge.State)
		} else if edge.Problem == "needs_pairing" && edge.Intent.Source.Node == e.relayManager.tasks.Node {
			status = e.i18n.T("relay_pair_required")
		}
		cb.Markdown(e.projectRefLabel(edge.Intent.Source) + " → " + e.projectRefLabel(edge.Intent.Target) + " · " + e.i18n.T(MsgKey("relay_"+edge.Intent.Preset)) + " · " + status)
		for _, ref := range []relayProjectRef{edge.Intent.Source, edge.Intent.Target} {
			if ref.Node != e.relayManager.tasks.Node {
				continue
			}
			name := e.relayManager.localProject(ref.Project)
			e.relayManager.mu.RLock()
			_, exists := e.relayManager.live.Inboxes[name]
			e.relayManager.mu.RUnlock()
			if !exists {
				cb.Note(e.i18n.Tf("relay_inbox_missing_target", e.projectRefLabel(ref)))
			}
		}
	}
	if b.State == "preview" {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage batch-confirm "+id))
	}
	if b.State != "cancelled" && ready < len(b.Edges) {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_cancel_pending"), "cmd:/relay manage batch-cancel "+id))
	}
	if reconciling {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_retry_sync"), "cmd:/relay manage batch-retry "+id))
	}
	if page > 0 {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_previous"), fmt.Sprintf("cmd:/relay manage batch %s %d", id, page-1)))
	}
	if page+1 < pages {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_next"), fmt.Sprintf("cmd:/relay manage batch %s %d", id, page+1)))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), fmt.Sprintf("cmd:/relay manage batch %s %d", id, page))).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build(), nil
}

func (e *Engine) approvalsCard(owner relaypeer.Owner, selectedPage ...int) (*Card, error) {
	card, err := e.approvalBatchForm(owner, "")
	if err != nil {
		return nil, err
	}
	cb := &CardBuilder{card: *card}
	cb.ButtonsEqual(DefaultBtn(e.i18n.T("sharing_review"), "cmd:/relay manage share-home"))
	for _, invite := range e.relayManager.peers.Pending() {
		if invite.Owner == owner {
			cb.Markdown(e.pairSummary(invite)).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_pair_approve"), "cmd:/relay peer decide "+invite.ID+" approve")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_pair_reject"), "cmd:/relay peer decide "+invite.ID+" reject"))
		}
	}
	return cb.Note(e.i18n.T("relay_approval_scope")).Build(), nil
}

func (e *Engine) relayInstancesCard() *Card {
	rm := e.relayManager
	cb := NewCard().Title(e.i18n.T("relay_instances"), "blue").ButtonsEqual(DefaultBtn(e.i18n.T("relay_local"), "cmd:/relay manage local")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_access"), "cmd:/relay manage access"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T("sharing_title"), "cmd:/relay manage share-home"))
	peers := rm.peers.Peers()
	sort.Slice(peers, func(i, j int) bool { return peers[i].Alias < peers[j].Alias })
	for _, peer := range peers {
		status := e.i18n.T(MsgRelayPeerOffline)
		if peer.Paused {
			status = e.i18n.T("relay_pause")
		} else if rm.peers.Online(peer.Node) {
			status = e.i18n.T(MsgRelayPeerOnline)
		}
		cb.ButtonsEqual(DefaultBtn(peer.Alias+" · "+status, "cmd:/relay manage node "+peer.Node))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerConnect), "cmd:/relay peer connect")).ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerInvite), "cmd:/relay peer invite")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
}

func (e *Engine) relayNodeCard(owner relaypeer.Owner, node string) (*Card, error) {
	rm := e.relayManager
	peer, ok := rm.peers.Peer(node)
	if !ok {
		return nil, errors.New("relay: unknown peer")
	}
	cb := NewCard().Title(peer.Alias, "blue").ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select-instance "+node))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_bindings"), "cmd:/relay manage bindings"))
	if rm.instanceAuthority(owner) {
		action := "pause"
		if peer.Paused {
			action = "resume"
		}
		generation := peer.Generation
		if generation == "" {
			generation = "legacy"
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_directory_share"), "cmd:/relay manage directory-check "+node+" "+generation))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("provider_sync_grant"), "cmd:/relay manage provider-sync-check "+node+" "+generation))
		pushAction, pushLabel := "provider-push-check", MsgKey("provider_push_grant")
		for _, grant := range peer.Grants {
			if grant.BindingID == "provider-push" {
				pushAction, pushLabel = "provider-push-revoke-check", "provider_push_revoke"
				break
			}
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(pushLabel), "cmd:/relay manage "+pushAction+" "+node+" "+generation))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_"+MsgKey(action)), "cmd:/relay manage node-check "+action+" "+node+" "+generation)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_unpair"), "cmd:/relay manage node-check unpair "+node+" "+generation)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_rename"), "cmd:/relay peer peer_rename"))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage node "+node)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_instances"), "cmd:/relay manage instances")).Build(), nil
}

func (e *Engine) cmdRelayManagement(p Platform, msg *Message, args []string) {
	if err := e.peerAuthority(p, msg); err != nil {
		e.reply(p, msg.ReplyCtx, err.Error())
		return
	}
	rm := e.relayManager
	if rm == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayNotAvailable))
		return
	}
	if err := rm.ensurePeers(); err != nil {
		e.reply(p, msg.ReplyCtx, e.relayPairError(err))
		return
	}
	owner := e.peerOwner(msg)
	_, sessions := e.sessionContextForKey(msg.SessionKey)
	if sessions == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T("relay_session_unavailable"))
		return
	}
	sessions.GetOrCreateActive(msg.SessionKey)
	action := "home"
	if len(args) > 0 {
		action = args[0]
	}
	ctx, cancel := context.WithTimeout(e.ctx, 8*time.Second)
	defer cancel()
	var card *Card
	var err error
	switch action {
	case "review":
		err = rm.decideReview(owner, args[1:], msg.Form)
		if err == nil {
			card = e.simpleCard(e.i18n.T("relay_tasks"), "green", e.i18n.T("relay_review_saved"))
		}
	case "share-home", "share-new", "share-preview", "share-all", "share-confirm", "share-status", "share-request", "share-approve", "share-reject", "share-review-all", "share-review-clear", "share-directory", "share-dir-preview":
		card, err = e.sharingAction(ctx, owner, action, args[1:], msg.Form)
	case "setup-inject", "setup-view", "setup-status", "setup-cancel", "setup-new":
		card, err = e.relaySetupAction(ctx, owner, action, args[1:])
	case "inbox-check":
		card = NewCard().Title(e.i18n.T("relay_inbox_confirm_button"), "blue").Markdown(e.i18n.T("relay_inbox_confirm_help")).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage inbox-confirm")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
	case "inbox-confirm":
		err = rm.authorizeManagementRoute(owner)
		if err == nil {
			err = rm.registerInboxExpected(owner.Project, relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}, true)
		}
		if err == nil {
			card, err = e.approvalsCard(owner)
		}
	case "home":
		card = e.relayHomeCard(owner)
	case "settings":
		card = e.relaySettingsCard(owner)
	case "agents":
		card, err = e.relayAgentsCard(owner, relayCardPage(args))
	case "queue":
		card, err = e.relayQueueCard(owner, relayCardPage(args))
	case "queue-edit":
		if len(args) != 3 {
			err = errSteerStale
			break
		}
		err = rm.manageFollowup(owner, args[2], args[1])
		if err == nil {
			card, err = e.relayQueueCard(owner, 0)
		}
	case "task-steer", "task-answer", "task-reassign":
		card, err = e.steerForm(owner, args)
	case "steer-preview":
		card, err = e.previewSteer(owner, msg.Form)
	case "steer-confirm", "steer-cancel":
		if len(args) != 2 {
			err = errSteerStale
			break
		}
		card, err = e.confirmSteer(ctx, owner, action, args[1])
	case "task-stop-tree":
		if len(args) != 2 {
			err = errSteerStale
			break
		}
		_, err = rm.exchange(ctx, "stop-tree", owner.Project, owner.Session, args[1], "", "")
		if err == nil {
			card, err = e.taskListCard(owner, 0)
		}
	case "instances":
		card = e.relayInstancesCard()
	case "local":
		card = e.localInstanceCard(owner)
	case "access":
		card = e.accessCard(owner)
	case "access-edit", "access-requests":
		card, err = e.accessFormCard(owner, action == "access-requests")
	case "access-request":
		if len(args) != 2 {
			err = errors.New("relay: role required")
		} else {
			err = rm.requestInstanceAccess(owner, args[1])
			card = e.accessCard(owner)
		}
	case "bindings-edit":
		card, err = e.bindingEditCard(owner)
	case "incoming":
		card, err = e.incomingBindings(owner)
	case "execution":
		card, err = e.bindingEditCard(owner, "execution")
	case "approval-batch":
		if len(args) != 2 {
			err = errors.New("relay: batch required")
		} else {
			card, err = e.approvalBatchForm(owner, args[1])
		}
	case "bulk-preview", "bulk-all", "bulk-select-all", "bulk-clear", "bulk-next", "bulk-previous":
		var f relayBulkForm
		f, err = rm.saveBulkForm(owner, msg.Form, action)
		if err == nil && (f.Kind == "bindings" || f.Kind == "execution") && f.State == "preview" {
			var batch relayBindingBatch
			batch, err = rm.bulkBindingBatch(f)
			if err == nil {
				card, err = e.bindingBatchCard(batch.ID, owner)
			}
		} else if err == nil {
			card = e.bulkCard(f)
		}
	case "bulk-confirm":
		if len(args) != 2 {
			err = errors.New("relay: form required")
		} else {
			card, err = e.confirmBulk(owner, args[1])
		}
	case "bindings":
		page := 0
		if len(args) > 1 {
			page, _ = strconv.Atoi(args[1])
		}
		card = e.relayBindingsCard(owner, page, len(args) > 2 && args[2] == "refresh")
	case "compose":
		card, err = e.relayComposeCard(owner)
	case "compose-submit":
		var id string
		id, err = rm.submitComposedTask(ctx, owner, msg.Form)
		if id != "" {
			card, err = e.relayTaskCard(p, msg, []string{"task", id})
		} else if err == nil {
			card = NewCard().Title(e.i18n.T("relay_tasks"), "blue").Note(e.i18n.T("relay_dispatch_pending")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")).Build()
		}
	case "select", "select-instance", "select-new":
		var draft relaySelectionDraft
		draft, err = rm.selectionDraft(owner, action == "select-new")
		if err == nil && action == "select-instance" {
			if len(args) != 2 && len(args) != 4 {
				err = errors.New("relay: instance selection required")
				break
			}
			if len(args) == 4 && (args[2] != draft.ID || args[3] != strconv.Itoa(draft.Revision)) {
				err = errors.New("relay: stale selection form")
				break
			}
			if args[1] != rm.tasks.Node {
				if _, exists := rm.peers.Peer(args[1]); !exists {
					err = errors.New("relay: unknown instance selection")
					break
				}
			}
			oldRevision := draft.Revision
			draft.Node = args[1]
			draft.Page = 0
			draft.Search = ""
			draft.Revision++
			err = rm.updateManagement(func(s *relayManagementState) error {
				if s.Drafts[draft.ID].Revision != oldRevision {
					return errors.New("relay: stale selection form")
				}
				s.Drafts[draft.ID] = draft
				return nil
			})
		}
		if err == nil {
			card, err = e.selectionCard(ctx, draft)
		}
	case "select-preview", "select-refresh", "select-previous", "select-next", "select-filter":
		var draft relaySelectionDraft
		draft, err = rm.saveSelection(owner, msg.Form, action)
		if err == nil && action == "select-preview" {
			var batch relayBindingBatch
			batch, err = rm.createSelectionBatch(draft)
			if err == nil {
				card, err = e.bindingBatchCard(batch.ID, owner)
			} else if retained, renderErr := e.selectionCard(ctx, draft); renderErr == nil {
				retained.Elements = append([]CardElement{CardMarkdown{Content: e.relayPairError(err)}}, retained.Elements...)
				card, err = retained, nil
			}
		} else if err == nil {
			card, err = e.selectionCard(ctx, draft)
		}
	case "batch", "batch-confirm", "batch-cancel", "batch-retry":
		validBatchArgs := len(args) == 2 || action == "batch" && len(args) == 3
		if !validBatchArgs {
			err = errors.New("relay: batch ID required")
			break
		}
		if action == "batch-retry" {
			err = rm.retryBindingBatch(args[1], owner)
		} else if action != "batch" {
			err = rm.confirmBindingBatch(args[1], owner, action == "batch-cancel")
		}
		if err == nil {
			page := 0
			if len(args) > 2 {
				page, _ = strconv.Atoi(args[2])
			}
			card, err = e.bindingBatchCard(args[1], owner, page)
		}
	case "approvals":
		page := 0
		if len(args) > 1 {
			page, _ = strconv.Atoi(args[1])
		}
		card, err = e.approvalsCard(owner, page)
	case "notice":
		if len(args) != 2 || args[1] != bindingNoticeKey(owner, "") {
			err = errors.New("relay: notification belongs to another project or chat")
			break
		}
		card, err = e.bindingNoticeStatusCard(owner)
	case "edge-approve", "edge-reject":
		if len(args) != 2 {
			err = errors.New("relay: request ID required")
			break
		}
		err = rm.approveBindingEdge(args[1], owner, action == "edge-approve")
		if err == nil {
			card, err = e.approvalsCard(owner)
		}
	case "node":
		if len(args) != 2 {
			err = errors.New("relay: instance required")
		} else {
			card, err = e.relayNodeCard(owner, args[1])
		}
	case "directory-check", "directory-confirm", "provider-sync-check", "provider-sync-confirm",
		"provider-push-check", "provider-push-confirm", "provider-push-revoke-check", "provider-push-revoke-confirm":
		if len(args) != 3 || !rm.instanceAuthority(owner) {
			err = errors.New(e.i18n.T("relay_error_instance_authority"))
			break
		}
		peer, exists := rm.peers.Peer(args[1])
		generation := peer.Generation
		if generation == "" {
			generation = "legacy"
		}
		if !exists || generation != args[2] {
			err = errors.New("relay: old instance action; refresh first")
			break
		}
		providerSync := strings.HasPrefix(action, "provider-sync-")
		title, help, confirm := MsgKey("relay_directory_share"), MsgKey("relay_directory_share_help"), "directory-confirm"
		scope := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Future: true, Operations: []string{"request"}}
		operation := "grant"
		if providerSync {
			title, help, confirm = "provider_sync_grant", "provider_sync_grant_help", "provider-sync-confirm"
			scope.BindingID, scope.Operations = "provider-sync", []string{"provider_sync"}
		} else if strings.HasPrefix(action, "provider-push-") {
			title, help, confirm = "provider_push_grant", "provider_push_grant_help", "provider-push-confirm"
			scope.BindingID, scope.Operations = "provider-push", []string{"provider_push"}
			if strings.HasPrefix(action, "provider-push-revoke-") {
				title, help, confirm, operation = "provider_push_revoke", "provider_push_revoke_help", "provider-push-revoke-confirm", "revoke"
			}
		}
		if strings.HasSuffix(action, "-check") {
			card = NewCard().Title(e.i18n.T(title), "blue").
				Markdown(peer.Alias + "\n" + e.i18n.T(help)).
				ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage "+confirm+" "+peer.Node+" "+generation)).
				ButtonsEqual(DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage node "+peer.Node)).Build()
		} else {
			_, err = rm.ManagePeer(ctx, PeerManagementRequest{Operation: operation, Owner: owner, Node: peer.Node,
				Scopes: []relaypeer.Scope{scope}})
			if err == nil {
				card, err = e.relayNodeCard(owner, peer.Node)
			}
		}
	case "node-check", "node-confirm":
		if len(args) != 4 || !rm.instanceAuthority(owner) {
			err = errors.New(e.i18n.T("relay_error_instance_authority"))
			break
		}
		peer, ok := rm.peers.Peer(args[2])
		generation := peer.Generation
		if generation == "" {
			generation = "legacy"
		}
		if !ok || generation != args[3] || args[1] != "pause" && args[1] != "resume" && args[1] != "unpair" {
			err = errors.New("relay: old instance action; refresh first")
			break
		}
		if action == "node-check" {
			var projects []string
			var bindings, running int
			projects, bindings, running, err = rm.peerImpact(peer.Node)
			if err != nil {
				break
			}
			card = NewCard().Title(e.i18n.T(MsgKey("relay_"+args[1]))+" · "+peer.Alias, "orange").Markdown(e.i18n.Tf("relay_lifecycle_counts", strings.Join(projects, ", "), bindings, running)).Markdown(e.i18n.T("relay_lifecycle_notice")).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage node-confirm "+strings.Join(args[1:], " "))).ButtonsEqual(DefaultBtn(e.i18n.T("relay_instances"), "cmd:/relay manage instances")).Build()
		} else {
			_, err = rm.ManagePeer(ctx, PeerManagementRequest{Operation: args[1], Owner: owner, Node: peer.Node})
			if err == nil {
				card = e.relayInstancesCard()
			}
		}
	case "drafts":
		page := 0
		if len(args) > 1 {
			page, _ = strconv.Atoi(args[1])
		}
		card, err = e.relayDraftsCard(owner, page)
	case "draft-open":
		var state relayManagementState
		state, err = rm.managementSnapshot()
		if err != nil {
			break
		}
		if len(args) != 2 || state.Drafts[args[1]].Owner != owner {
			err = errors.New("relay: draft unavailable")
			break
		}
		card, err = e.selectionCard(ctx, state.Drafts[args[1]])
	case "draft-delete":
		if len(args) != 3 {
			err = errors.New("relay: draft identity required")
			break
		}
		err = rm.deleteRelayDraft(owner, args[1], args[2])
		if err == nil {
			card, err = e.relayDraftsCard(owner, 0)
		}
	case "tasks", "task", "task-stop", "task-continue":
		card, err = e.relayTaskCard(p, msg, args)
	default:
		err = errors.New("relay: unknown management action")
	}
	if err != nil {
		if errors.Is(err, errSteerStale) {
			e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T("relay_tasks"), "orange").Note(e.i18n.T("relay_stale")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")).Build())
			return
		}
		e.reply(p, msg.ReplyCtx, e.relayPairError(err))
		return
	}
	if card != nil {
		e.replyWithCard(p, msg.ReplyCtx, card)
	}
}

func (e *Engine) relayTaskCard(p Platform, msg *Message, args []string) (*Card, error) {
	rm := e.relayManager
	if args[0] == "tasks" {
		return e.taskListCard(e.peerOwner(msg), relayCardPage(args))
	}
	if len(args) > 1 && args[0] == "task-stop" {
		task, err := rm.StopTask(e.name, msg.SessionKey, args[1])
		if err != nil {
			return nil, err
		}
		return NewCard().Title(e.i18n.T("relay_tasks"), "blue").Note(relayStateText(e.i18n, task.State)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")).Build(), nil
	}
	if len(args) > 1 {
		task, err := rm.QueryTask(e.name, msg.SessionKey, args[1])
		if err != nil {
			return nil, err
		}
		if args[0] == "task-continue" {
			if !task.Terminal() {
				return nil, errors.New("relay: task has not finished")
			}
			if err := e.continueRelayResult(p, msg, task); err != nil {
				return nil, err
			}
			task, err = rm.QueryTask(e.name, msg.SessionKey, task.ID)
			if err != nil {
				return nil, err
			}
		}
		page := 0
		if len(args) > 2 {
			page, _ = strconv.Atoi(args[2])
		}
		body := []rune(relayResultText(task))
		pages := max(1, (len(body)+3999)/4000)
		page = min(max(0, page), pages-1)
		start := min(len(body), page*4000)
		cb := NewCard().Title(e.i18n.T("relay_tasks"), "blue").Note(e.taskIdentity(task)).Markdown(relayStateText(e.i18n, task.State)).Markdown(string(body[start:min(len(body), start+4000)]))
		e.taskActions(cb, task, true)
		if tasks, err := rm.tasks.List(); err == nil {
			n := 0
			for i := len(tasks) - 1; i >= 0 && n < 5; i-- {
				child := &tasks[i]
				if child.SourceRoute.ParentID != task.ID || child.SourceRoute.User != msg.UserID {
					continue
				}
				if _, err := rm.QueryTask(e.name, msg.SessionKey, child.ID); err != nil {
					continue
				}
				if n == 0 {
					cb.Note(e.i18n.T("relay_related"))
				}
				cb.ButtonsEqual(DefaultBtn(e.taskIdentity(child), "cmd:/relay manage task "+child.ID))
				n++
			}
		}
		if task.Continuation != "" {
			cb.Note(e.i18n.T(MsgKey("relay_continue_" + task.Continuation)))
		}
		if task.ModelRead {
			cb.Note(e.i18n.T("relay_model_read"))
		}
		if page > 0 {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_previous"), "cmd:/relay manage task "+task.ID+" "+strconv.Itoa(page-1)))
		}
		if page+1 < pages {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_next"), "cmd:/relay manage task "+task.ID+" "+strconv.Itoa(page+1)))
		}
		if task.Terminal() && task.Continuation == "" {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_continue_result"), "cmd:/relay manage task-continue "+task.ID))
		}
		return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage task "+task.ID+" "+strconv.Itoa(page))).ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build(), nil
	}
	return e.taskListCard(e.peerOwner(msg), 0)
}
